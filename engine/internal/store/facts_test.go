// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package store

import (
	"context"
	"testing"
	"time"
)

// Station ceiling (ADR-006): the station's PWM of the plug-in, cleared with
// the unplug; the rating and phases of a device; applied_a of a power ack.
func TestDeviceFacts(t *testing.T) {
	s := testDB(t)
	ctx := context.Background()
	dev := "t-facts-1"
	if _, err := s.db.Exec(`INSERT INTO devices (device_id) VALUES ($1)`, dev); err != nil {
		t.Fatal(err)
	}
	if f, err := s.DeviceFacts(ctx, dev); err != nil || f.StationMaxA != nil || f.RatedA != nil || f.Phases != nil {
		t.Fatalf("fresh device %+v %v", f, err)
	}
	a := 16.0
	if ch, err := s.SetStationMax(ctx, dev, &a); err != nil || !ch {
		t.Fatalf("set %v %v", ch, err)
	}
	if ch, _ := s.SetStationMax(ctx, dev, &a); ch {
		t.Fatal("the same value reported as a change")
	}
	r, p := 32.0, 3
	if ch, err := s.SetRating(ctx, dev, &r, &p); err != nil || !ch {
		t.Fatalf("rating %v %v", ch, err)
	}
	f, _ := s.DeviceFacts(ctx, dev)
	if f.StationMaxA == nil || *f.StationMaxA != 16 || *f.RatedA != 32 || *f.Phases != 3 {
		t.Fatalf("facts %+v", f)
	}
	now := time.Now()
	if err := s.SetPlugIn(ctx, dev, &now); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.DeviceFacts(ctx, dev); f.StationMaxA == nil {
		t.Fatal("a plug-in must keep the station PWM reported with it")
	}
	if err := s.SetPlugIn(ctx, dev, nil); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.DeviceFacts(ctx, dev); f.StationMaxA != nil || f.RatedA == nil {
		t.Fatalf("after the unplug %+v", f)
	}

	// applied_a: the newest report of a command wins
	if _, err := s.db.Exec(`INSERT INTO limits (device_id, command_id, limit_a, source, priority, starts_at, expires_at)
		VALUES ($1, 41, 20, 'operator', 0, now(), now() + interval '1 hour')`, dev); err != nil {
		t.Fatal(err)
	}
	a1, a2 := 16.0, 13.0
	if _, err := s.AckCommands(ctx, []Ack{
		{CommandID: 41, Device: dev, Via: "pwm", Applied: true, At: now, AppliedA: &a1},
		{CommandID: 41, Device: dev, Via: "pwm", Applied: true, At: now.Add(time.Second), AppliedA: &a2},
	}); err != nil {
		t.Fatal(err)
	}
	var got float64
	if err := s.db.QueryRow(`SELECT applied_a FROM limits WHERE command_id = 41`).Scan(&got); err != nil || got != 13 {
		t.Fatalf("applied_a %v %v", got, err)
	}
}
