// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package main

// Station ceiling in a digital session (ADR-006, 14.12.2026). The EV sees
// 5 % for the whole digital session, so the server's EVSEMaxCurrent (ISO
// 15118-20: power) is all that limits it; it must never exceed what the
// station carries:
//
//	static ceiling  max_current_a (settings), rules rated_current_a and
//	                install_max_current_a, the device's rated_a (status):
//	                MaxCurrentA, the schedule's PMax
//	station's PWM   cp station.max_a (or station.duty by IEC 61851-1), this
//	                plug-in only: a cap on the limit (secc.Config.StationA),
//	                so a later raise still reaches the EV
//
// A device that reports none of them behaves as before.

import (
	"context"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/events"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/secc"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/store"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/tunnel"
)

var mLimitCapped = reg.Counter("engine_limit_capped_total",
	"Limit changes after which the station's own PWM holds the EV below the limit in force.")

// whyStation: refresh reason after the station's PWM changed.
const whyStation = "station pwm changed"

// applyFacts: the device's rating lowers the static ceiling, its phases the
// station's; the station's PWM of this plug-in is the cap StationA.
func applyFacts(cfg secc.Config, f store.Facts) secc.Config {
	if f.RatedA != nil && *f.RatedA > 0 && *f.RatedA < cfg.MaxCurrentA {
		cfg.MaxCurrentA = *f.RatedA
	}
	if f.Phases != nil && (*f.Phases == 1 || *f.Phases == 3) && *f.Phases < max(cfg.Phases, 1) {
		cfg.Phases = *f.Phases
	}
	if f.StationMaxA != nil && *f.StationMaxA >= 0 {
		a := *f.StationMaxA
		cfg.StationA = &a
	}
	return cfg
}

// stationPWM records the station's current by its PWM from a CP report (the
// device's station.max_a, else station.duty by IEC 61851-1); a change gives
// the running session a new loop answer at once. Without an EV (A, unplug)
// there is none.
func (e *engine) stationPWM(ctx context.Context, device string, st tunnel.CPState) {
	var a *float64
	if st.Event != "unplugged" && st.EV != "" && st.EV != "A" {
		if v, ok := st.StationMaxA(control.StationCurrent); ok {
			a = &v
		}
	}
	if a == nil && st.Station == nil && st.Event != "unplugged" {
		return // a report without the station's PWM: keep what is known
	}
	changed, err := e.db.SetStationMax(ctx, device, a)
	if err != nil {
		e.log.Warn("station pwm", "device", device, "err", err)
		return
	}
	if !changed || st.Event == "plugged" || st.Event == "unplugged" {
		return // a plug-in change refreshes anyway (plugChanged)
	}
	if e.coord.owns(device) {
		go e.w.do(device, func() { e.refresh(device, whyStation) })
	} else {
		e.dropStation(device)
	}
}

// cappedEvent: the station's PWM holds the EV below the limit in force.
func cappedEvent(device string, cfg secc.Config) (events.Event, bool) {
	req, sta, capped := cfg.Capped()
	if !capped {
		return events.Event{}, false
	}
	d := map[string]any{"requested_a": req, "applied_a": sta, "source": "station_pwm"}
	if cfg.CommandID != 0 {
		d["command_id"] = cfg.CommandID
	}
	return events.Event{Type: events.LimitCapped, Device: device, SessionID: sessionLater,
		Time: time.Now().UTC(), Data: d}, true
}
