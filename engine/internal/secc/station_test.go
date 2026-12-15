// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package secc

import (
	"testing"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/exi"
)

func fp(v float64) *float64 { return &v }

// The station's PWM caps the EV (EVSEMaxCurrent and the loop pair) while the
// schedule stays at the static ceiling, so a later raise of the station's PWM
// reaches the EV; 0 (station at 100 %) is a pause; the EV's minimum never
// lifts the current above the station's.
func TestStationPWMCapISO2(t *testing.T) {
	c := cfg
	c.StationA = fp(16)
	st, res := replay(t, c)
	want := cfg.MaxCurrentA * cfg.NominalVoltageV * float64(cfg.phasesFor(st.EV.EnergyMode))
	if got := res["ChargeParameterDiscoveryReq"].Schedules[0].Entries[0].PMax.Float(); got != want {
		t.Fatalf("PMax %v, want the static ceiling %v", got, want)
	}
	if got := res["ChargeParameterDiscoveryReq"].EVSEMaxCurrent.Float(); got != 16 {
		t.Fatalf("CPD EVSEMaxCurrent %v, want the station's 16", got)
	}
	if got := res["ChargingStatusReq"].EVSEMaxCurrent.Float(); got != 16 {
		t.Fatalf("loop EVSEMaxCurrent %v", got)
	}
	// a limit below the station's: the limit; above it: the station's
	c.LimitA, c.CommandID = 12, 1
	if a, _ := c.CurrentFor(st); a != 12 {
		t.Fatalf("limit 12 under station 16: %v", a)
	}
	c.LimitA = 25
	if a, _ := c.CurrentFor(st); a != 16 {
		t.Fatalf("limit 25 over station 16: %v", a)
	}
	if req, sta, capped := c.Capped(); !capped || req != 25 || sta != 16 {
		t.Fatalf("capped %v %v %v", req, sta, capped)
	}
	// the station lowers its PWM mid-session: a new loop answer
	c.LimitA, c.CommandID = 0, 0
	before, _, _ := CachePair(st, c)
	c.StationA = fp(10)
	after, _, _ := CachePair(st, c)
	if string(before) == string(after) {
		t.Fatal("the station's lower PWM did not change the loop answer")
	}
	if a, _ := c.CurrentFor(st); a != 10 {
		t.Fatalf("station 10: %v", a)
	}
	// below the EV's minimum (the recorded EV: 10 A): never lifted above the
	// station; what the station allows is below the minimum: 0, known as such
	c.StationA = fp(6)
	if a, _, below := c.CurrentForEV(st); a != 0 || below != 6 {
		t.Fatalf("station 6 under the EV minimum: %v below %v", a, below)
	}
	if _, _, _ = CachePair(st, c); st.CLBelowMin == nil || *st.CLBelowMin != 6 {
		t.Fatalf("CLBelowMin %v", st.CLBelowMin)
	}
	// an operator limit below the minimum is raised to it (28.11.2026) while
	// the station carries it; no 6 A floor in a digital session
	c.StationA, c.LimitA, c.CommandID = fp(16), 3, 2
	if a, raised, below := c.CurrentForEV(st); a != 10 || !raised || below != 0 {
		t.Fatalf("limit 3 A: %v %v %v", a, raised, below)
	}
	if _, _, _ = CachePair(st, c); st.CLBelowMin != nil {
		t.Fatal("CLBelowMin left set")
	}
	c.LimitA, c.CommandID = 0, 0
	// no energy at the station: a pause
	c.StationA = fp(0)
	if a, _ := c.CurrentFor(st); a != 0 {
		t.Fatalf("station at 100 %%: %v, want a pause", a)
	}
	// raised again: back to the ceiling
	c.StationA = fp(40)
	if a, _ := c.CurrentFor(st); a != 32 {
		t.Fatalf("station 40 over the ceiling 32: %v", a)
	}
	if _, _, capped := c.Capped(); capped {
		t.Fatal("station above the ceiling reported as capped")
	}
}

func TestStationPWMCapISO20(t *testing.T) {
	e := newEV20(t, "TLSv1.3", cfg20)
	e.setup(exi.ModeDynamic)
	e.cfg.StationA = fp(10) // the station lowers its PWM after the parameter discovery
	r := e.stepLoop(e.loop(exi.ModeDynamic, 40, 0))
	if r.TargetPower == nil || r.TargetPower.Float() != 10*230*3 {
		t.Fatalf("target %v, want the station's 10 A", r.TargetPower)
	}
	e.cfg.StationA = fp(13)
	p, _ := CachePairOf(e.st, e.cfg, e.now.Add(time.Minute))
	d, _ := exi.DecodeISO20Res(p.PT, p.Res)
	if d.TargetPower.Float() != 13*230*3 {
		t.Fatalf("raised station PWM: target %v", d.TargetPower.Float())
	}
	// the EV declared 1380 W as its minimum: a limit of 1 A (690 W) is raised
	// to it; a station whose PWM carries less (here a pretend 1 A) gives 0
	e.cfg.LimitA, e.cfg.CommandID = 1, 3
	p, _ = CachePairOf(e.st, e.cfg, e.now.Add(2*time.Minute))
	d, _ = exi.DecodeISO20Res(p.PT, p.Res)
	if d.TargetPower.Float() != 1380 || e.st.CLBelowMin != nil {
		t.Fatalf("limit below the EV minimum: target %v", d.TargetPower.Float())
	}
	e.cfg.LimitA, e.cfg.CommandID, e.cfg.StationA = 0, 0, fp(1)
	p, _ = CachePairOf(e.st, e.cfg, e.now.Add(3*time.Minute))
	d, _ = exi.DecodeISO20Res(p.PT, p.Res)
	if d.TargetPower.Float() != 0 || e.st.CLBelowMin == nil {
		t.Fatalf("station below the EV minimum: target %v", d.TargetPower.Float())
	}
}
