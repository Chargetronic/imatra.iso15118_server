// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package secc

import (
	"testing"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/exi"
)

// replay runs the recorded Josev session with c up to (and including) the
// first ChargingStatusReq and returns the state and the responses by type.
func replay(t *testing.T, c Config) (*State, map[string]*exi.Response) {
	t.Helper()
	types, msgs := loadVectors(t)
	env := testEnv(recordedSessionID(t, msgs))
	st := NewState(env.Now())
	out := map[string]*exi.Response{}
	for i, m := range msgs {
		r, err := Step(st, c, env, m)
		if err != nil {
			t.Fatal(err)
		}
		if res, ok := r.Response.(*exi.Response); ok {
			out[types[i]] = res
		}
		if types[i] == "ChargingStatusReq" || st.Phase == PhaseEnded {
			break
		}
	}
	return st, out
}

// ADR-006: PMax is the ceiling, whatever limit holds at the start; the limit
// is EVSEMaxCurrent, so a later raise reaches the EV (it was capped by a PMax
// at the limit of the moment before).
func TestPMaxIsTheCeiling(t *testing.T) {
	c := cfg
	c.LimitA = 16 // above the recorded EV's minimum (10 A)
	st, res := replay(t, c)
	cpd := res["ChargeParameterDiscoveryReq"]
	if cpd == nil || len(cpd.Schedules) != 1 {
		t.Fatal("no schedule")
	}
	want := cfg.MaxCurrentA * cfg.NominalVoltageV * float64(cfg.phasesFor(st.EV.EnergyMode))
	if got := cpd.Schedules[0].Entries[0].PMax.Float(); got != want {
		t.Fatalf("PMax %v, want the ceiling %v", got, want)
	}
	if got := res["ChargingStatusReq"].EVSEMaxCurrent.Float(); got != 16 {
		t.Fatalf("EVSEMaxCurrent %v under a 16 A limit", got)
	}
	up := cfg // limit cleared
	if a, _ := up.CurrentFor(st); a != 32 {
		t.Fatalf("after the raise %v", a)
	}
}

// A limit in watts is converted with the session's phases; below the EV's
// minimum it is raised to it; 0 is a pause (EVSEMaxCurrent 0).
func TestLimitForTheSession(t *testing.T) {
	st, _ := replay(t, cfg)
	if st.EV.EVMinCurrentA == nil || st.EV.EnergyMode == nil {
		t.Fatal("no EV data")
	}
	ph := cfg.phasesFor(st.EV.EnergyMode)
	c := cfg
	c.LimitW = 10 * 230 * float64(ph)
	if a, raised := c.CurrentFor(st); a != 10 || raised {
		t.Fatalf("W limit: %v A", a)
	}
	c = cfg
	c.LimitA = *st.EV.EVMinCurrentA / 2
	if a, raised := c.CurrentFor(st); a != *st.EV.EVMinCurrentA || !raised {
		t.Fatalf("below the EV minimum: %v (min %v)", a, *st.EV.EVMinCurrentA)
	}
	c = cfg
	c.CommandID = 7 // a direct limit of 0: a pause
	if a, _ := c.CurrentFor(st); a != 0 {
		t.Fatalf("pause: %v", a)
	}
	if l, pause, has := c.BasicCurrent(); !has || !pause || l != 0 {
		t.Fatal("basic pause")
	}
	c = cfg
	c.LimitA = 3
	if l, pause, _ := c.BasicCurrent(); pause || l != 6 {
		t.Fatalf("basic: 3 A -> %v", l)
	}
}

// One phase offered: ServiceDiscoveryRes has only AC_single_phase_core, a
// three-phase request is refused (V2G2-476).
func TestOfferOnePhase(t *testing.T) {
	c := cfg
	c.ProfPhases = 1 // the profile in force asks for one phase
	st, res := replay(t, c)
	sd := res["ServiceDiscoveryReq"]
	if len(sd.EnergyModes) != 1 || sd.EnergyModes[0] != exi.ModeACSingle {
		t.Fatalf("energy modes %v", sd.EnergyModes)
	}
	if st.OfferedPhases != 1 {
		t.Fatal(st.OfferedPhases)
	}
	// the recorded EV asks for three phases: the request is refused
	if cpd := res["ChargeParameterDiscoveryReq"]; cpd.ResponseCode != exi.RCFailedWrongEnergyTransferMode || st.Phase != PhaseEnded {
		t.Fatalf("three-phase request answered %s", exi.RCName(cpd.ResponseCode))
	}
	auto := cfg
	auto.PhasesAuto = true
	w := 2000.0
	auto.ProfW = &w // 2 kW: below three phases at 6 A
	if auto.OfferPhases() != 1 {
		t.Fatal("phases_auto")
	}
	st3, res3 := replay(t, cfg)
	if len(res3["ServiceDiscoveryReq"].EnergyModes) != 2 || st3.OfferedPhases != 3 {
		t.Fatal("three-phase station offers both")
	}
}

// The phases fallback (ADR-006, 29.11.2026): an EV that left a one-phase
// offer — refused when it asked for three phases, or gone after
// ServiceDiscovery — gets both phases for the rest of the plug-in.
func TestSinglePhaseLeft(t *testing.T) {
	c := cfg
	c.ProfPhases = 1
	st, _ := replay(t, c) // the recorded EV asks for three phases: refused
	if stage, left := st.SinglePhaseLeft(c); !left || stage != "charge_parameter_discovery" {
		t.Fatalf("refused three-phase request: %q %v", stage, left)
	}
	// gone after ServiceDiscovery: no mode asked for
	gone := &State{OfferedPhases: 1, Phase: PhasePaymentSel}
	if stage, left := gone.SinglePhaseLeft(c); !left || stage != "service_discovery" {
		t.Fatalf("left after ServiceDiscovery: %q %v", stage, left)
	}
	// not a rejection: both offered, a one-phase station, a mode agreed
	both := &State{OfferedPhases: 3, Phase: PhasePaymentSel}
	m := exi.ModeACSingle
	agreed := &State{OfferedPhases: 1, Phase: PhaseEnded}
	agreed.EV.EnergyMode = &m
	one := c
	one.Phases = 1
	for i, x := range []struct {
		st *State
		c  Config
	}{{both, c}, {gone, one}, {agreed, c}} {
		if _, left := x.st.SinglePhaseLeft(x.c); left {
			t.Fatalf("case %d taken for a rejection", i)
		}
	}
	// the fallback: both phases whatever the profile says
	c.OfferBoth = true
	if c.OfferPhases() != 3 {
		t.Fatal("OfferBoth ignored")
	}
	st2, res := replay(t, c)
	if len(res["ServiceDiscoveryReq"].EnergyModes) != 2 || st2.OfferedPhases != 3 {
		t.Fatal("fallback session offers both")
	}
	if cpd := res["ChargeParameterDiscoveryReq"]; cpd.ResponseCode == exi.RCFailedWrongEnergyTransferMode {
		t.Fatal("three-phase request refused under the fallback")
	}
}

// The local termination's StopCharging carries the rule's delay.
func TestNotifyMaxDelay(t *testing.T) {
	c := cfg
	c.NotifyMaxDelayS = 60
	st, _ := replay(t, c)
	r := &exi.Response{Kind: exi.KindChargingStatus, SessionID: st.sessionIDBytes()}
	fillMandatory(r, c, st)
	notify(r, c, NotificationStopCharging)
	if r.NotificationMaxDelay != 60 || r.EVSENotification != NotificationStopCharging {
		t.Fatalf("%+v", r)
	}
	notify(r, c, NotificationNone)
	if r.EVSENotification != NotificationNone {
		t.Fatal("none")
	}
}

// V2G2-224: an EV profile above PMax (the ceiling) is refused.
func TestChargingProfileAbovePMax(t *testing.T) {
	st, _ := replay(t, cfg)
	st.Phase = PhasePowerDelivery // as after ChargeParameterDiscovery
	start, tuple := exi.ProgressStart, st.TupleID
	q := &exi.Request{Kind: exi.KindPowerDelivery, Type: "PowerDeliveryReq", SessionID: st.sessionIDBytes(),
		ChargeProgress: &start, SAScheduleTupleID: &tuple,
		ChargingProfile: []exi.ProfileEntry{{Start: 0, MaxPower: exi.MakePV(cfg.ceilingW(st)*2, exi.UnitW, 0)}}}
	res, _ := stepISO2(st, cfg, testEnv(st.sessionIDBytes()), q)
	if res.ResponseCode != exi.RCFailedChargingProfileInvalid {
		t.Fatalf("got %s", exi.RCName(res.ResponseCode))
	}
	st2, _ := replay(t, cfg)
	st2.Phase = PhasePowerDelivery
	q.SessionID = st2.sessionIDBytes()
	q.ChargingProfile = []exi.ProfileEntry{{Start: 0, MaxPower: exi.MakePV(cfg.ceilingW(st2), exi.UnitW, 0)}}
	if res, _ := stepISO2(st2, cfg, testEnv(st2.sessionIDBytes()), q); res.ResponseCode != exi.RCOK {
		t.Fatalf("at PMax: %s", exi.RCName(res.ResponseCode))
	}
}
