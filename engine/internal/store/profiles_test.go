// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package store

import (
	"context"
	"testing"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
)

// ADR-006: profiles as the API stores them, the plug-in time, a TxProfile
// cleared with its plug-in, a limit in watts and a pause.
func TestProfilesAndLimits(t *testing.T) {
	s := testDB(t)
	ctx := context.Background()
	dev := "t-prof-1"
	if _, err := s.db.Exec(`INSERT INTO devices (device_id) VALUES ($1)`, dev); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PlugIn(ctx, dev); p != nil {
		t.Fatal("not plugged in yet")
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := s.SetPlugIn(ctx, dev, &at); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PlugIn(ctx, dev); p == nil || !p.Equal(at) {
		t.Fatalf("plug-in %v", p)
	}
	for _, q := range []string{
		`INSERT INTO charging_profiles (device_id, profile_id, stack_level, purpose, kind, schedule)
		 VALUES ($1, 1, 0, 'TxProfile', 'Relative', '{"charging_rate_unit":"A","charging_schedule_period":[{"start_period":0,"limit":8,"number_phases":1}]}')`,
		`INSERT INTO charging_profiles (device_id, profile_id, stack_level, purpose, kind, schedule)
		 VALUES ($1, 2, 0, 'ChargingStationMaxProfile', 'Absolute', '{"start_schedule":"2026-01-01T00:00:00Z","charging_rate_unit":"W","charging_schedule_period":[{"start_period":0,"limit":7400}]}')`,
	} {
		if _, err := s.db.Exec(q, dev); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := s.ChargingProfiles(ctx, dev)
	if err != nil || len(ps) != 2 {
		t.Fatalf("%d profiles, %v", len(ps), err)
	}
	l := control.At(ps, at.Add(time.Minute), &at)
	if l.A == nil || *l.A != 8 || l.W == nil || *l.W != 7400 || l.Phases == nil || *l.Phases != 1 {
		t.Fatalf("composite %+v", l)
	}
	if err := s.SaveComposite(ctx, dev, at, control.Composite(ps, at, time.Hour, &at)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ClearTxProfiles(ctx, dev); err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	devs, err := s.LimitDevices(ctx)
	if err != nil || len(devs) != 1 || devs[0] != dev {
		t.Fatalf("devices with a profile %v %v", devs, err)
	}
	if _, err := s.db.Exec(`INSERT INTO limits (device_id, limit_a, limit_w, expires_at, source) VALUES ($1, 0, 2300, now() + interval '1 minute', 't')`, dev); err != nil {
		t.Fatal(err)
	}
	lim, err := s.ActiveLimit(ctx, dev)
	if err != nil || lim == nil || lim.LimitW != 2300 || lim.LimitA != 0 {
		t.Fatalf("limit %+v %v", lim, err)
	}
	if _, err := s.db.Exec(`INSERT INTO limits (device_id, limit_a, expires_at, source) VALUES ($1, 0, now() + interval '1 minute', 't')`, dev); err != nil {
		t.Fatal("a limit of 0 (pause) must be accepted:", err)
	}
	if err := s.SetPlugIn(ctx, dev, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PlugIn(ctx, dev); p != nil {
		t.Fatal("unplugged")
	}
}

// The phases fallback lives with the plug-in: set once, cleared by the next
// plug-in or the unplug.
func TestPhasesBoth(t *testing.T) {
	s := testDB(t)
	ctx := context.Background()
	dev := "t-phases-1"
	if err := s.EnsureDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.SetPlugIn(ctx, dev, &now); err != nil {
		t.Fatal(err)
	}
	if b, err := s.PhasesBoth(ctx, dev); err != nil || b {
		t.Fatalf("new plug-in: %v %v", b, err)
	}
	if ch, err := s.SetPhasesBoth(ctx, dev); err != nil || !ch {
		t.Fatalf("first set: %v %v", ch, err)
	}
	if ch, _ := s.SetPhasesBoth(ctx, dev); ch {
		t.Fatal("second set reported as a change")
	}
	if b, _ := s.PhasesBoth(ctx, dev); !b {
		t.Fatal("not set")
	}
	if err := s.SetPlugIn(ctx, dev, nil); err != nil { // unplugged
		t.Fatal(err)
	}
	if b, _ := s.PhasesBoth(ctx, dev); b {
		t.Fatal("kept after the unplug")
	}
	if b, err := s.PhasesBoth(ctx, "t-phases-none"); err != nil || b {
		t.Fatalf("unknown device: %v %v", b, err)
	}
}
