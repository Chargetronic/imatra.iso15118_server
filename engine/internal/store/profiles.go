// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
)

// ChargingProfiles: the device's charging profiles (ADR-006), as the API
// stored them.
func (s *Store) ChargingProfiles(ctx context.Context, device string) ([]control.Profile, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT profile_id, stack_level, purpose, kind, COALESCE(recurrency_kind, ''), valid_from, valid_to, schedule
		FROM charging_profiles WHERE device_id = $1`, device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []control.Profile
	for rows.Next() {
		var p control.Profile
		var from, to sql.NullTime
		var sched []byte
		if err := rows.Scan(&p.ID, &p.StackLevel, &p.Purpose, &p.Kind, &p.RecurrencyKind, &from, &to, &sched); err != nil {
			return nil, err
		}
		if from.Valid {
			p.ValidFrom = &from.Time
		}
		if to.Valid {
			p.ValidTo = &to.Time
		}
		if json.Unmarshal(sched, &p.Schedule) != nil || p.Validate() != nil {
			continue // written by the API after the same checks; skip what cannot be used
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ClearTxProfiles: a TxProfile lives as long as the plug-in it was set in
// (OCPP: until the end of the transaction). n: how many were removed.
func (s *Store) ClearTxProfiles(ctx context.Context, device string) (int64, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM charging_profiles WHERE device_id = $1 AND purpose = 'TxProfile'`, device)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// SaveComposite: the composite schedule last computed, for the API.
func (s *Store) SaveComposite(ctx context.Context, device string, at time.Time, entries []control.Entry) error {
	b, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO device_composite (device_id, computed_at, entries) VALUES ($1, $2, $3)
		ON CONFLICT (device_id) DO UPDATE SET computed_at = EXCLUDED.computed_at, entries = EXCLUDED.entries`,
		device, at, b)
	return err
}

// PlugIn: when the EV now plugged in was plugged in; nil: none plugged in.
func (s *Store) PlugIn(ctx context.Context, device string) (*time.Time, error) {
	var t sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT plugged_at FROM devices WHERE device_id = $1`, device).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !t.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t.Time, nil
}

// SetPlugIn: the device's plug-in started at t, or ended (nil). A new
// plug-in, or none, starts without the phases fallback.
func (s *Store) SetPlugIn(ctx context.Context, device string, t *time.Time) error {
	q := `UPDATE devices SET plugged_at = $2, phases_both = false WHERE device_id = $1`
	if t == nil { // the station's PWM belongs to the plug-in
		q = `UPDATE devices SET plugged_at = $2, phases_both = false, station_max_a = NULL WHERE device_id = $1`
	}
	_, err := s.db.ExecContext(ctx, q, device, t)
	return err
}

// Facts: what the device reported about the station and itself (ADR-006,
// station ceiling): the station's current by its PWM in this plug-in, the
// rating and phases of a device with its own controller. Nil: not reported.
type Facts struct {
	StationMaxA *float64
	RatedA      *float64
	Phases      *int
}

// DeviceFacts reads them (all nil for an unknown device).
func (s *Store) DeviceFacts(ctx context.Context, device string) (Facts, error) {
	var f Facts
	var sm, ra sql.NullFloat64
	var ph sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT station_max_a, rated_a, device_phases FROM devices WHERE device_id = $1`,
		device).Scan(&sm, &ra, &ph)
	if errors.Is(err, sql.ErrNoRows) {
		return f, nil
	}
	if sm.Valid {
		f.StationMaxA = &sm.Float64
	}
	if ra.Valid {
		f.RatedA = &ra.Float64
	}
	if ph.Valid {
		p := int(ph.Int64)
		f.Phases = &p
	}
	return f, err
}

// SetStationMax: the station's current by its PWM now (nil: none). True when
// it changed.
func (s *Store) SetStationMax(ctx context.Context, device string, a *float64) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE devices SET station_max_a = $2 WHERE device_id = $1 AND station_max_a IS DISTINCT FROM $2`, device, a)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// SetRating: the rating and phases a device with its own controller reports
// with connect (nil: none). True when they changed.
func (s *Store) SetRating(ctx context.Context, device string, ratedA *float64, phases *int) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE devices SET rated_a = $2, device_phases = $3
		WHERE device_id = $1 AND (rated_a IS DISTINCT FROM $2 OR device_phases IS DISTINCT FROM $3)`, device, ratedA, phases)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// PhasesBoth: the plug-in is offered one and three phases (an EV left a
// one-phase offer in it; secc.State.SinglePhaseLeft).
func (s *Store) PhasesBoth(ctx context.Context, device string) (bool, error) {
	var b bool
	err := s.db.QueryRowContext(ctx, `SELECT phases_both FROM devices WHERE device_id = $1`, device).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return b, err
}

// SetPhasesBoth: offer both phases for the rest of the plug-in. True when it
// changed (the first rejection of the plug-in).
func (s *Store) SetPhasesBoth(ctx context.Context, device string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE devices SET phases_both = true WHERE device_id = $1 AND NOT phases_both`, device)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}
