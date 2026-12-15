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
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/events"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/exi"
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

var mNotDrawing = reg.Counter("engine_ev_not_drawing_total",
	"Digital sessions in the loop allowed at least the EV's minimum where the EV took no current for EV_NOT_DRAWING_S.")

// belowMin: the session's loop answer turned to 0 because what the station
// allows is below the minimum the EV declared (secc.State.CLBelowMin): the
// pause is the server's, said once when it starts.
func (e *engine) belowMin(device string, before *float64, st *secc.State) {
	if before != nil || st.CLBelowMin == nil {
		return
	}
	d := map[string]any{"allowed_a": *st.CLBelowMin}
	if st.EV.EVMinCurrentA != nil {
		d["ev_min_a"] = *st.EV.EVMinCurrentA
	}
	if st.EV.EVMinPowerW != nil {
		d["ev_min_w"] = *st.EV.EVMinPowerW
	}
	e.feedLater(events.Event{Type: events.LimitBelowEVMin, Device: device, SessionID: sessionLater,
		Time: time.Now().UTC(), Plug: st.Plug, Data: d})
}

// notDrawing: on every loop sample of a session in its Charging Loop given
// a current above 0 (not the server's own pause), the device's power: below
// EV_NOT_DRAWING_W for EV_NOT_DRAWING_S, the EV takes nothing although it
// may (its battery is full, its own schedule, a minimum higher than it
// declared): ev.not_drawing, once until it draws again. The EV does not say
// why; the server only says that.
func (e *engine) notDrawing(ctx context.Context, device string, st *secc.State) {
	allowed := loopAllowed(st, e.stationConfig(ctx, device).Limit().Pause)
	waitS := envF("EV_NOT_DRAWING_S", 60)
	minW := envF("EV_NOT_DRAWING_W", 100)
	now := time.Now()
	idle := false
	if allowed > 0 {
		if w, ok := e.powerNow(ctx, device); ok && w < minW {
			idle = true
		}
	}
	since, said := e.idleMark(ctx, device, idle, now)
	if !idle || said || now.Sub(since).Seconds() < waitS {
		return
	}
	e.idleSaid(ctx, device)
	mNotDrawing.Inc()
	d := map[string]any{"since": since.UTC().Format(time.RFC3339), "allowed_a": allowed}
	if st.CLMaxCurrent == nil {
		delete(d, "allowed_a")
	}
	if st.EV.EVMinCurrentA != nil {
		d["ev_min_a"] = *st.EV.EVMinCurrentA
	}
	e.feedLater(events.Event{Type: events.EVNotDrawing, Device: device, SessionID: sessionLater,
		Time: now.UTC(), Plug: st.Plug, Data: d})
}

// loopAllowed: the current the EV in its Charging Loop is given, 0 outside
// the loop or in a pause (the operator's, or the server's below the EV's
// minimum); ISO 15118-20 (the target is power): 1 when above 0.
func loopAllowed(st *secc.State, paused bool) float64 {
	switch {
	case paused || st.Phase != secc.PhaseCharging || st.CLBelowMin != nil:
		return 0
	case st.CLMaxCurrent != nil:
		return st.CLMaxCurrent.Float()
	case st.Protocol == exi.NamespaceISO20AC:
		return 1
	}
	return 0
}

// powerNow: the device's power as last reported (hs:<device> pw, kept from
// power.changed in the feed); in-memory without Valkey.
func (e *engine) powerNow(ctx context.Context, device string) (float64, bool) {
	if vk := e.vk(); vk != nil {
		v, err := vk.HGet(ctx, "hs:"+device, "pw").Float64()
		if err != nil {
			return 0, err == redis.Nil // never reported: nothing flows
		}
		return v, true
	}
	idleMu.Lock()
	defer idleMu.Unlock()
	return lastPowerW[device], true // never reported: nothing flows
}

// notePower keeps the last power without Valkey (one engine instance).
func (e *engine) notePower(device string, w float64) {
	if e.vk() != nil {
		return
	}
	idleMu.Lock()
	lastPowerW[device] = w
	idleMu.Unlock()
}

var (
	idleMu     sync.Mutex
	idleSince  = map[string]time.Time{}
	idleDone   = map[string]bool{}
	lastPowerW = map[string]float64{}
)

// idleMark records since when the EV takes nothing (cleared when it draws);
// said: ev.not_drawing went out for this idle period.
func (e *engine) idleMark(ctx context.Context, device string, idle bool, now time.Time) (since time.Time, said bool) {
	if vk := e.vk(); vk != nil {
		k := "nd:" + device
		if !idle {
			vk.Del(ctx, k)
			return now, false
		}
		vk.HSetNX(ctx, k, "since", now.UnixMilli())
		vk.Expire(ctx, k, 48*time.Hour)
		h, err := vk.HMGet(ctx, k, "since", "said").Result()
		if err != nil || len(h) < 2 {
			return now, false
		}
		ms, _ := strconv.ParseInt(fmt.Sprint(h[0]), 10, 64)
		return time.UnixMilli(ms), h[1] != nil
	}
	idleMu.Lock()
	defer idleMu.Unlock()
	if !idle {
		delete(idleSince, device)
		delete(idleDone, device)
		return now, false
	}
	if _, ok := idleSince[device]; !ok {
		idleSince[device] = now
	}
	return idleSince[device], idleDone[device]
}

func (e *engine) idleSaid(ctx context.Context, device string) {
	if vk := e.vk(); vk != nil {
		vk.HSet(ctx, "nd:"+device, "said", 1)
		return
	}
	idleMu.Lock()
	idleDone[device] = true
	idleMu.Unlock()
}
