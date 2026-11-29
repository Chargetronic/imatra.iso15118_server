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
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET plugged_at = $2, phases_both = false WHERE device_id = $1`, device, t)
	return err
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
