// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package main

import (
	"context"
	"testing"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/exi"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/rules"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/secc"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/store"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/tunnel"
)

func f64(v float64) *float64 { return &v }
func i(v int) *int           { return &v }

// The static ceiling is the lowest of the settings, the device's rating and
// the rules; phases the lowest; the station's PWM is a cap, not the ceiling.
func TestCeilingSources(t *testing.T) {
	base := secc.Config{MaxCurrentA: 32, Phases: 3, NominalVoltageV: 230}
	for _, c := range []struct {
		name    string
		f       store.Facts
		r       string
		ceiling float64
		phases  int
		eff     float64
	}{
		{"nothing reported", store.Facts{}, `{}`, 32, 3, 32},
		{"rating", store.Facts{RatedA: f64(16), Phases: i(1)}, `{}`, 16, 1, 16},
		{"rule below rating", store.Facts{RatedA: f64(20)}, `{"install_max_current_a": 13}`, 13, 3, 13},
		{"station pwm", store.Facts{StationMaxA: f64(10)}, `{"rated_current_a": 25}`, 25, 3, 10},
		{"station above all", store.Facts{StationMaxA: f64(51)}, `{}`, 32, 3, 32},
		{"station no energy", store.Facts{StationMaxA: f64(0)}, `{}`, 32, 3, 0},
	} {
		cfg := applyRules(applyFacts(base, c.f), rules.Parse([]byte(c.r)))
		if cfg.MaxCurrentA != c.ceiling || cfg.Phases != c.phases || cfg.EffectiveCurrentA() != c.eff {
			t.Errorf("%s: ceiling %v phases %v effective %v", c.name, cfg.MaxCurrentA, cfg.Phases, cfg.EffectiveCurrentA())
		}
	}
}

func TestCappedEvent(t *testing.T) {
	cfg := secc.Config{MaxCurrentA: 32, Phases: 3, NominalVoltageV: 230, LimitA: 20, CommandID: 7, StationA: f64(16)}
	ev, ok := cappedEvent("d1", cfg)
	d, _ := ev.Data.(map[string]any)
	if !ok || d["requested_a"] != 20.0 || d["applied_a"] != 16.0 || d["command_id"] != int64(7) {
		t.Fatalf("capped %v %+v", ok, ev)
	}
	cfg.LimitA = 12
	if _, ok := cappedEvent("d1", cfg); ok {
		t.Fatal("a limit below the station's PWM is not capped")
	}
}

// station.max_a as sent, else from station.duty; nothing without them.
func TestStationMaxFromReport(t *testing.T) {
	for _, c := range []struct {
		station map[string]any
		a       float64
		ok      bool
	}{
		{map[string]any{"duty": 53.3, "max_a": 31.0}, 31, true},
		{map[string]any{"duty": 26.6}, 15.96, true},
		{map[string]any{"duty": 5.0}, 0, false},
		{nil, 0, false},
	} {
		a, ok := tunnel.CPState{Station: c.station}.StationMaxA(control.StationCurrent)
		if ok != c.ok || (ok && (a-c.a > 1e-9 || c.a-a > 1e-9)) {
			t.Errorf("%v: %v %v", c.station, a, ok)
		}
	}
}

func TestNotDrawingBookkeeping(t *testing.T) {
	e := &engine{st: newMemState()} // without Valkey: in memory
	dev := "t-idle-1"
	if w, ok := e.powerNow(context.Background(), dev); !ok || w != 0 {
		t.Fatal("never reported: nothing flows")
	}
	e.notePower(dev, 3200)
	if w, _ := e.powerNow(context.Background(), dev); w != 3200 {
		t.Fatal("power not kept")
	}
	t0 := time.Now()
	if since, said := e.idleMark(context.Background(), dev, true, t0); !since.Equal(t0) || said {
		t.Fatal("first idle mark")
	}
	if since, _ := e.idleMark(context.Background(), dev, true, t0.Add(time.Minute)); !since.Equal(t0) {
		t.Fatal("idle since moved")
	}
	e.idleSaid(context.Background(), dev)
	if _, said := e.idleMark(context.Background(), dev, true, t0.Add(2*time.Minute)); !said {
		t.Fatal("said once per idle period")
	}
	e.idleMark(context.Background(), dev, false, t0.Add(3*time.Minute)) // draws again
	if since, said := e.idleMark(context.Background(), dev, true, t0.Add(4*time.Minute)); said || !since.Equal(t0.Add(4*time.Minute)) {
		t.Fatal("a new idle period")
	}
}

func TestLoopAllowed(t *testing.T) {
	pv := exi.MakePV(16, exi.UnitA, 1)
	st := &secc.State{Phase: secc.PhaseCharging, CLMaxCurrent: &pv}
	if loopAllowed(st, false) != 16 || loopAllowed(st, true) != 0 {
		t.Fatal("charging, paused")
	}
	b := 4.0
	st.CLBelowMin = &b
	if loopAllowed(st, false) != 0 {
		t.Fatal("the server's own pause below the EV minimum")
	}
	if loopAllowed(&secc.State{Phase: secc.PhasePowerDelivery}, false) != 0 {
		t.Fatal("outside the loop")
	}
	if loopAllowed(&secc.State{Phase: secc.PhaseCharging, Protocol: exi.NamespaceISO20AC}, false) != 1 {
		t.Fatal("-20 in the loop")
	}
}
