// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

// Package control is the power-control model of a device (ADR-006): what the
// EV may draw now, from the station's ceiling, the operator's charging
// profiles and its direct limit, and how that value is given to the EV in
// each protocol. Pure functions: no I/O, no clock but the time passed in.
//
// Charging profiles follow OCPP 2.0.1 Smart Charging (the same fields in
// snake case): ChargingStationMaxProfile caps everything, TxProfile (the
// current plug-in) overrides TxDefaultProfile, the highest stack level of a
// purpose wins, a period limit of 0 is a pause.
package control

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

// Profile purposes, kinds and recurrences (OCPP 2.0.1 names).
const (
	PurposeStationMax = "ChargingStationMaxProfile"
	PurposeTxDefault  = "TxDefaultProfile"
	PurposeTx         = "TxProfile"

	KindAbsolute  = "Absolute"
	KindRecurring = "Recurring"
	KindRelative  = "Relative"

	RecurDaily  = "Daily"
	RecurWeekly = "Weekly"

	UnitA = "A" // amps per phase
	UnitW = "W" // watts over all phases
)

// BasicMinA: the lowest current a PWM signal can offer (IEC 61851-1, 10 %
// duty). In basic mode a lower limit above 0 is raised to it; 0 is a pause
// (PWM off, X1, constant +12 V).
const BasicMinA = 6

// AutoMinA: the EV minimum assumed by the auto phase rule when the EV has not
// told its own yet (the phases are chosen before ChargeParameterDiscovery).
const AutoMinA = 6

type Period struct {
	StartPeriod  int     `json:"start_period"` // seconds from the start of the schedule
	Limit        float64 `json:"limit"`        // in the schedule's unit; 0 = pause
	NumberPhases *int    `json:"number_phases,omitempty"`
}

type Schedule struct {
	StartSchedule    *time.Time `json:"start_schedule,omitempty"` // Absolute, Recurring
	Duration         *int       `json:"duration,omitempty"`       // seconds; none: open-ended
	ChargingRateUnit string     `json:"charging_rate_unit"`       // A or W
	MinChargingRate  *float64   `json:"min_charging_rate,omitempty"`
	Periods          []Period   `json:"charging_schedule_period"`
}

type Profile struct {
	ID             int64      `json:"id"`
	StackLevel     int        `json:"stack_level"`
	Purpose        string     `json:"charging_profile_purpose"`
	Kind           string     `json:"charging_profile_kind"`
	RecurrencyKind string     `json:"recurrency_kind,omitempty"`
	ValidFrom      *time.Time `json:"valid_from,omitempty"`
	ValidTo        *time.Time `json:"valid_to,omitempty"`
	Schedule       Schedule   `json:"charging_schedule"`
}

// Validate checks a profile as the API receives it.
func (p Profile) Validate() error {
	switch p.Purpose {
	case PurposeStationMax, PurposeTxDefault, PurposeTx:
	default:
		return fmt.Errorf("charging_profile_purpose: %q", p.Purpose)
	}
	if p.StackLevel < 0 || p.StackLevel > 99 {
		return errors.New("stack_level: 0..99")
	}
	s := p.Schedule
	switch p.Kind {
	case KindAbsolute:
		if s.StartSchedule == nil {
			return errors.New("an Absolute profile needs start_schedule")
		}
	case KindRecurring:
		if s.StartSchedule == nil {
			return errors.New("a Recurring profile needs start_schedule")
		}
		if p.RecurrencyKind != RecurDaily && p.RecurrencyKind != RecurWeekly {
			return errors.New("recurrency_kind: Daily or Weekly")
		}
		if s.Duration != nil && *s.Duration > recurrence(p.RecurrencyKind) {
			return errors.New("duration longer than the recurrence")
		}
	case KindRelative:
		if p.Purpose == PurposeStationMax {
			return errors.New("a ChargingStationMaxProfile cannot be Relative")
		}
	default:
		return fmt.Errorf("charging_profile_kind: %q", p.Kind)
	}
	if p.RecurrencyKind != "" && p.Kind != KindRecurring {
		return errors.New("recurrency_kind only with a Recurring profile")
	}
	if s.ChargingRateUnit != UnitA && s.ChargingRateUnit != UnitW {
		return errors.New("charging_rate_unit: A or W")
	}
	if s.Duration != nil && *s.Duration <= 0 {
		return errors.New("duration must be positive")
	}
	if len(s.Periods) == 0 || len(s.Periods) > 1024 {
		return errors.New("charging_schedule_period: 1..1024 periods")
	}
	if s.Periods[0].StartPeriod != 0 {
		return errors.New("the first period starts at 0")
	}
	for i, q := range s.Periods {
		if i > 0 && q.StartPeriod <= s.Periods[i-1].StartPeriod {
			return errors.New("periods in rising start_period")
		}
		if q.Limit < 0 || math.IsNaN(q.Limit) || math.IsInf(q.Limit, 0) {
			return errors.New("limit must be 0 or more")
		}
		if q.NumberPhases != nil && *q.NumberPhases != 1 && *q.NumberPhases != 3 {
			return errors.New("number_phases: 1 or 3")
		}
	}
	if p.ValidFrom != nil && p.ValidTo != nil && !p.ValidTo.After(*p.ValidFrom) {
		return errors.New("valid_to before valid_from")
	}
	return nil
}

func recurrence(kind string) int {
	if kind == RecurWeekly {
		return 7 * 86400
	}
	return 86400
}

// start of the schedule instance that holds at t; ok false: not started
// (Relative without a plug-in, Absolute in the future).
func (p Profile) start(t time.Time, plugIn *time.Time) (time.Time, bool) {
	switch p.Kind {
	case KindRelative:
		if plugIn == nil {
			return time.Time{}, false
		}
		return *plugIn, !t.Before(*plugIn)
	case KindRecurring:
		r := time.Duration(recurrence(p.RecurrencyKind)) * time.Second
		s := *p.Schedule.StartSchedule
		if t.Before(s) {
			return s, false
		}
		return s.Add(t.Sub(s) / r * r), true
	default:
		s := *p.Schedule.StartSchedule
		return s, !t.Before(s)
	}
}

// at: the period in force at t, or nil when the profile says nothing then.
func (p Profile) at(t time.Time, plugIn *time.Time) *Period {
	if p.ValidFrom != nil && t.Before(*p.ValidFrom) || p.ValidTo != nil && !t.Before(*p.ValidTo) {
		return nil
	}
	s, ok := p.start(t, plugIn)
	if !ok {
		return nil
	}
	off := int(t.Sub(s) / time.Second)
	if p.Schedule.Duration != nil && off >= *p.Schedule.Duration {
		return nil
	}
	var cur *Period
	for i := range p.Schedule.Periods {
		if p.Schedule.Periods[i].StartPeriod <= off {
			cur = &p.Schedule.Periods[i]
		}
	}
	return cur
}

// edges: the times after t (up to horizon) at which the profile's answer may
// change.
func (p Profile) edges(t, horizon time.Time, plugIn *time.Time) []time.Time {
	var out []time.Time
	add := func(x time.Time) {
		if x.After(t) && !x.After(horizon) {
			out = append(out, x)
		}
	}
	if p.ValidFrom != nil {
		add(*p.ValidFrom)
	}
	if p.ValidTo != nil {
		add(*p.ValidTo)
	}
	instance := func(s time.Time) {
		for _, q := range p.Schedule.Periods {
			add(s.Add(time.Duration(q.StartPeriod) * time.Second))
		}
		if p.Schedule.Duration != nil {
			add(s.Add(time.Duration(*p.Schedule.Duration) * time.Second))
		}
	}
	switch p.Kind {
	case KindRelative:
		if plugIn != nil {
			instance(*plugIn)
		}
	case KindRecurring:
		r := time.Duration(recurrence(p.RecurrencyKind)) * time.Second
		s := *p.Schedule.StartSchedule
		if t.After(s) {
			s = s.Add(t.Sub(s) / r * r)
		}
		for ; !s.After(horizon); s = s.Add(r) {
			instance(s)
		}
	default:
		instance(*p.Schedule.StartSchedule)
	}
	return out
}

// Limit is what the profiles say at one moment: a cap in amps per phase and
// a cap in watts (each optional; both apply), the phases asked for, and
// whether it is a pause.
type Limit struct {
	A         *float64 `json:"limit_a,omitempty"`
	W         *float64 `json:"limit_w,omitempty"`
	Phases    *int     `json:"number_phases,omitempty"`
	Pause     bool     `json:"pause,omitempty"`
	ProfileID int64    `json:"profile_id,omitempty"` // the Tx/TxDefault profile in force
}

func (l Limit) Empty() bool { return l.A == nil && l.W == nil && !l.Pause }

func (l *Limit) cap(unit string, v float64) {
	if v <= 0 {
		l.Pause = true
	}
	p := &l.A
	if unit == UnitW {
		p = &l.W
	}
	if *p == nil || v < **p {
		x := v
		*p = &x
	}
}

// At: the composite of the profiles at t (OCPP composite schedule): the
// ChargingStationMaxProfile with the highest stack level in force caps; the
// TxProfile with the highest stack level in force (plugged in only), else the
// TxDefaultProfile with the highest, sets the value. plugIn: start of the
// current plug-in, nil when no EV is plugged in.
func At(profiles []Profile, t time.Time, plugIn *time.Time) Limit {
	var out Limit
	top := func(purpose string) (*Profile, *Period) {
		var bp *Profile
		var bq *Period
		for i := range profiles {
			p := &profiles[i]
			if p.Purpose != purpose {
				continue
			}
			q := p.at(t, plugIn)
			if q == nil {
				continue
			}
			if bp == nil || p.StackLevel > bp.StackLevel || p.StackLevel == bp.StackLevel && p.ID > bp.ID {
				bp, bq = p, q
			}
		}
		return bp, bq
	}
	if p, q := top(PurposeStationMax); p != nil {
		out.cap(p.Schedule.ChargingRateUnit, q.Limit)
	}
	var p *Profile
	var q *Period
	if plugIn != nil {
		p, q = top(PurposeTx)
	}
	if p == nil {
		p, q = top(PurposeTxDefault)
	}
	if p != nil {
		out.cap(p.Schedule.ChargingRateUnit, q.Limit)
		out.Phases = q.NumberPhases
		out.ProfileID = p.ID
	}
	return out
}

// Next: the first time after t (within 48 h) at which At may change; zero:
// none.
func Next(profiles []Profile, t time.Time, plugIn *time.Time) time.Time {
	horizon := t.Add(48 * time.Hour)
	var best time.Time
	for _, p := range profiles {
		for _, x := range p.edges(t, horizon, plugIn) {
			if best.IsZero() || x.Before(best) {
				best = x
			}
		}
	}
	return best
}

// Entry of a composite schedule.
type Entry struct {
	Start    time.Time `json:"start"`
	Duration int       `json:"duration"` // seconds
	Limit
}

// Composite: the composite schedule from t for d (OCPP GetCompositeSchedule):
// consecutive entries with what holds in each.
func Composite(profiles []Profile, t time.Time, d time.Duration, plugIn *time.Time) []Entry {
	end := t.Add(d)
	var edges []time.Time
	for _, p := range profiles {
		edges = append(edges, p.edges(t, end, plugIn)...)
	}
	edges = append(edges, end)
	sort.Slice(edges, func(i, j int) bool { return edges[i].Before(edges[j]) })
	var out []Entry
	cur := t
	for _, x := range edges {
		if !x.After(cur) {
			continue
		}
		l := At(profiles, cur, plugIn)
		if n := len(out); n > 0 && same(out[n-1].Limit, l) {
			out[n-1].Duration += int(x.Sub(cur) / time.Second)
		} else {
			out = append(out, Entry{Start: cur, Duration: int(x.Sub(cur) / time.Second), Limit: l})
		}
		cur = x
	}
	return out
}

func same(a, b Limit) bool {
	eq := func(x, y *float64) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	ep := func(x, y *int) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return eq(a.A, b.A) && eq(a.W, b.W) && ep(a.Phases, b.Phases) && a.Pause == b.Pause && a.ProfileID == b.ProfileID
}

// Current: the limit in amps per phase for a session on `phases` phases at
// `voltage`; ok false: no limit (the ceiling holds).
func (l Limit) Current(phases int, voltage float64) (float64, bool) {
	if l.Pause {
		return 0, true
	}
	if phases <= 0 {
		phases = 1
	}
	c, ok := math.Inf(1), false
	if l.A != nil {
		c, ok = *l.A, true
	}
	if l.W != nil && voltage > 0 {
		c, ok = math.Min(c, *l.W/(voltage*float64(phases))), true
	}
	if !ok {
		return 0, false
	}
	return c, true
}

// ForEV: the current given to the EV in a digital session. 0 is a pause. A
// limit above 0 but below the EV's minimum is raised to it (decision
// 28.11.2026: the EV chooses its level within what is allowed and never
// draws more than told; its real minimum is not known to us), never above
// the ceiling. raised: the value was raised to the EV minimum.
func ForEV(limit, ceiling float64, evMin *float64) (out float64, raised bool) {
	if limit <= 0 {
		return 0, false
	}
	out = math.Min(limit, ceiling)
	if evMin != nil && *evMin > 0 && out < *evMin {
		return math.Min(*evMin, ceiling), true
	}
	return out, false
}

// Basic: the current for basic mode (PWM). pause: PWM off (X1); otherwise
// the limit, raised to the PWM minimum.
func Basic(limit, ceiling float64) (out float64, pause bool) {
	if limit <= 0 {
		return 0, true
	}
	return math.Min(math.Max(limit, BasicMinA), ceiling), false
}

// Phases: how many phases to offer the EV at the start of a session.
// station: the station's (and the rules') maximum; asked: the profile's
// number_phases (nil: not set); auto: the rule phases_auto — one phase when
// the power allowed is below the three-phase minimum of the EV.
func Phases(station int, asked *int, auto bool, l Limit, ceilingA, voltage float64, evMin *float64) int {
	if station != 3 {
		return 1
	}
	if asked != nil {
		if *asked == 1 {
			return 1
		}
		return 3
	}
	if !auto {
		return 3
	}
	if l.Pause {
		return 3 // nothing to choose for: the next value decides at the next session
	}
	min := float64(AutoMinA)
	if evMin != nil && *evMin > 0 {
		min = *evMin
	}
	a, ok := l.Current(3, voltage)
	if !ok {
		return 3
	}
	if math.Min(a, ceilingA) < min {
		return 1
	}
	return 3
}

// StationCurrent: the current a station offers by its own PWM duty cycle,
// amps per phase (IEC 61851-1, Table A.8). ok false: the duty carries no
// current (3–7 %: the station's own digital signal; a value the table does not
// allow). 100 %: no energy available, 0 (a pause).
func StationCurrent(duty float64) (a float64, ok bool) {
	switch {
	case duty >= 99.5: // X1, constant +12 V
		return 0, true
	case duty < 8 || duty > 97:
		return 0, false
	case duty < 10:
		return BasicMinA, true
	case duty <= 85:
		return duty * 0.6, true
	case duty <= 96:
		return (duty - 64) * 2.5, true
	default:
		return 80, true
	}
}
