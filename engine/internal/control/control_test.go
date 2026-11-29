// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package control

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func absolute(id int64, purpose string, level int, unit string, start time.Time, periods ...Period) Profile {
	return Profile{ID: id, StackLevel: level, Purpose: purpose, Kind: KindAbsolute,
		Schedule: Schedule{StartSchedule: &start, ChargingRateUnit: unit, Periods: periods}}
}

func TestValidate(t *testing.T) {
	ok := absolute(1, PurposeTxDefault, 0, UnitA, t0, Period{StartPeriod: 0, Limit: 16})
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Profile{
		absolute(1, "Other", 0, UnitA, t0, Period{Limit: 16}),
		absolute(1, PurposeTxDefault, 0, "kW", t0, Period{Limit: 16}),
		absolute(1, PurposeTxDefault, 0, UnitA, t0, Period{StartPeriod: 10, Limit: 16}),
		absolute(1, PurposeTxDefault, 0, UnitA, t0, Period{Limit: 16}, Period{StartPeriod: 0, Limit: 8}),
		absolute(1, PurposeTxDefault, 0, UnitA, t0, Period{Limit: -1}),
		absolute(1, PurposeTxDefault, 0, UnitA, t0, Period{Limit: 16, NumberPhases: ptr(2)}),
		{ID: 1, Purpose: PurposeStationMax, Kind: KindRelative, Schedule: Schedule{ChargingRateUnit: UnitA, Periods: []Period{{Limit: 1}}}},
		{ID: 1, Purpose: PurposeTxDefault, Kind: KindRecurring, Schedule: Schedule{StartSchedule: &t0, ChargingRateUnit: UnitA, Periods: []Period{{Limit: 1}}}},
	}
	for i, p := range bad {
		if p.Validate() == nil {
			t.Errorf("#%d accepted", i)
		}
	}
}

// Station maximum caps, Tx overrides TxDefault, the highest stack level wins.
func TestAtComposite(t *testing.T) {
	plug := t0.Add(time.Hour)
	ps := []Profile{
		absolute(1, PurposeStationMax, 0, UnitA, t0, Period{Limit: 20}),
		absolute(2, PurposeTxDefault, 0, UnitA, t0, Period{Limit: 32}, Period{StartPeriod: 7200, Limit: 10}),
		absolute(3, PurposeTxDefault, 1, UnitW, t0.Add(3*time.Hour), Period{Limit: 0}),
		{ID: 4, Purpose: PurposeTx, Kind: KindRelative, Schedule: Schedule{ChargingRateUnit: UnitA,
			Periods: []Period{{Limit: 8, NumberPhases: ptr(1)}}, Duration: ptr(1800)}},
	}
	l := At(ps, t0.Add(30*time.Minute), nil)
	if *l.A != 20 || l.Pause || l.ProfileID != 2 {
		t.Fatalf("before the plug-in: %+v", l)
	}
	l = At(ps, plug.Add(time.Minute), &plug)
	if *l.A != 8 || *l.Phases != 1 || l.ProfileID != 4 {
		t.Fatalf("Tx: %+v", l)
	}
	l = At(ps, plug.Add(31*time.Minute), &plug) // Tx over, TxDefault period 2 (from 02:00)? not yet: 01:31
	if *l.A != 20 || l.ProfileID != 2 {
		t.Fatalf("after Tx: %+v", l)
	}
	l = At(ps, t0.Add(150*time.Minute), &plug)
	if *l.A != 10 {
		t.Fatalf("second period: %+v", l)
	}
	l = At(ps, t0.Add(4*time.Hour), &plug)
	if !l.Pause || l.ProfileID != 3 {
		t.Fatalf("pause from the higher stack level: %+v", l)
	}
	if n := Next(ps, plug, &plug); !n.Equal(plug.Add(1800 * time.Second)) {
		t.Fatalf("next change %v", n)
	}
}

func TestRecurringAndComposite(t *testing.T) {
	night := t0.Add(22 * time.Hour)
	p := Profile{ID: 1, Purpose: PurposeTxDefault, Kind: KindRecurring, RecurrencyKind: RecurDaily,
		Schedule: Schedule{StartSchedule: &night, ChargingRateUnit: UnitW, Duration: ptr(8 * 3600),
			Periods: []Period{{Limit: 11000}, {StartPeriod: 4 * 3600, Limit: 3700, NumberPhases: ptr(1)}}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	day2 := night.Add(24*time.Hour + 5*time.Hour) // 03:00 on the third day
	l := At([]Profile{p}, day2, nil)
	if *l.W != 3700 || *l.Phases != 1 {
		t.Fatalf("%+v", l)
	}
	if !At([]Profile{p}, t0.Add(12*time.Hour), nil).Empty() {
		t.Fatal("noon: no profile in force")
	}
	c := Composite([]Profile{p}, t0.Add(20*time.Hour), 12*time.Hour, nil)
	if len(c) != 4 || c[0].Duration != 7200 || *c[1].Limit.W != 11000 || c[1].Duration != 4*3600 || *c[2].Limit.W != 3700 || !c[3].Limit.Empty() {
		t.Fatalf("composite %+v", c)
	}
}

func TestCurrentForEVAndBasic(t *testing.T) {
	l := Limit{W: ptr(4140.0)}
	if a, _ := l.Current(3, 230); a != 6 {
		t.Fatal(a)
	}
	if a, _ := l.Current(1, 230); a != 18 {
		t.Fatal(a)
	}
	if out, raised := ForEV(3, 32, ptr(6.0)); out != 6 || !raised {
		t.Fatal(out, raised)
	}
	if out, _ := ForEV(0, 32, ptr(6.0)); out != 0 {
		t.Fatal("0 is a pause")
	}
	if out, raised := ForEV(40, 32, nil); out != 32 || raised {
		t.Fatal(out)
	}
	if out, pause := Basic(3, 32); out != 6 || pause {
		t.Fatal(out)
	}
	if _, pause := Basic(0, 32); !pause {
		t.Fatal("basic 0 = X1")
	}
}

func TestPhases(t *testing.T) {
	low := Limit{W: ptr(2000.0)}
	if Phases(3, nil, false, low, 32, 230, nil) != 3 {
		t.Fatal("no auto: by station")
	}
	if Phases(3, nil, true, low, 32, 230, nil) != 1 {
		t.Fatal("auto: 2 kW is below 3 x 6 A")
	}
	if Phases(3, nil, true, Limit{W: ptr(5000.0)}, 32, 230, nil) != 3 {
		t.Fatal("auto: 5 kW fits three phases")
	}
	if Phases(3, ptr(1), false, Limit{}, 32, 230, nil) != 1 || Phases(1, ptr(3), false, Limit{}, 32, 230, nil) != 1 {
		t.Fatal("asked phases within the station's")
	}
}
