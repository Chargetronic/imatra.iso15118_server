// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

// Package secc is the ISO 15118-2 SECC state machine of the cloud engine.
//
// It is a pure function: Step(state, config, message) -> (new state, response).
// No I/O, no clocks except the injected Now, no goroutines. All session state
// lives in State, which the caller loads before and stores after every step,
// so any engine instance can serve any message (stateless engine).
//
// Scope: ISO 15118-2, AC, EIM (ExternalPayment); ISO 15118-20, AC, EIM
// (iso20.go); DIN 70121 only to read the EV's SoC (din.go).
package secc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/control"
	"github.com/chargetronic/imatra.iso15118_server/engine/internal/exi"
)

// Phase is the position of the session in the ISO 15118-2 message sequence
// (V2G2-538: any other request in a phase is a sequence error).
type Phase string

const (
	PhaseAppHand       Phase = "WaitSupportedAppProtocol"
	PhaseSessionSetup  Phase = "WaitSessionSetup"
	PhaseServiceDisc   Phase = "WaitServiceDiscovery"
	PhasePaymentSel    Phase = "WaitPaymentServiceSelection"
	PhaseAuthorization Phase = "WaitAuthorization"
	PhaseChargeParam   Phase = "WaitChargeParameterDiscovery"
	PhasePowerDelivery Phase = "WaitPowerDelivery"
	PhaseCharging      Phase = "Charging"
	PhaseStopped       Phase = "ChargingStopped" // after PowerDelivery(Stop)
	PhaseEnded         Phase = "Ended"
)

// Station-side limits and identity, from the device configuration.
//
// Power model (ADR-006): MaxCurrentA (station and business rules) is the
// ceiling; the schedule given to the EV (PMax) is the ceiling, so a raise of
// the limit always reaches the EV. What the EV may draw now is the limit
// (LimitA / LimitW / Pause, from the operator's limit or charging profiles),
// given in every Charging Loop answer as EVSEMaxCurrent.
type Config struct {
	EVSEID          string  `json:"evse_id"`
	MaxCurrentA     float64 `json:"max_current_a"`     // ceiling: station limit (its PWM) and business rules, never exceeded
	NominalVoltageV float64 `json:"nominal_voltage_v"` // no voltage measurement: nominal
	Phases          int     `json:"phases"`            // 1 or 3: the station's (and the rules') maximum
	// LimitA / LimitW: the operator's direct limit (a command: CommandID set)
	// in amps per phase or in watts over the session's phases (converted with
	// them); both 0 with a command: a pause. Never above MaxCurrentA.
	LimitA float64 `json:"limit_a"`
	LimitW float64 `json:"limit_w,omitempty"`
	// The charging profiles in force (control.At), without the direct limit:
	// Cap* from the ChargingStationMaxProfile (always applies), Prof* from
	// the TxProfile / TxDefaultProfile (replaced by a direct limit).
	CapA      *float64 `json:"cap_a,omitempty"`
	CapW      *float64 `json:"cap_w,omitempty"`
	ProfA     *float64 `json:"prof_a,omitempty"`
	ProfW     *float64 `json:"prof_w,omitempty"`
	ProfPause bool     `json:"prof_pause,omitempty"`
	// ProfPhases: number_phases of the profile in force (0: not set);
	// ProfID: that profile.
	ProfPhases int   `json:"prof_phases,omitempty"`
	ProfID     int64 `json:"prof_id,omitempty"`
	// StationA: the current the station offers now by its own PWM, as the
	// device reports it (cp station.max_a, IEC 61851-1); nil: unknown (no
	// station PWM, or a device with its own controller). It varies within a
	// plug-in, so it is a cap like the ChargingStationMaxProfile, not part of
	// MaxCurrentA: the schedule (PMax, -20 EVSEMaxPower in the parameter
	// discovery) stays at the static ceiling and a later raise of the
	// station's PWM still reaches the EV (V2G2-315, -673). 0: no energy (the
	// station at 100 %), a pause.
	StationA *float64 `json:"station_a,omitempty"`
	// PhasesAuto: the rule phases_auto (one phase when the power allowed is
	// below the three-phase minimum of the EV).
	PhasesAuto bool `json:"phases_auto,omitempty"`
	// OfferBoth: offer one and three phases whatever the profile or the rule
	// says: an EV left an earlier session of this plug-in in which it was
	// offered one phase only (phases.rejected). Until the unplug.
	OfferBoth bool `json:"offer_both,omitempty"`
	// phasesNow (set by for20): the phases the station would offer now, before
	// a -20 session's own phases are applied; differs from the session's
	// when its phases changed (service renegotiation).
	phasesNow int
	// stationPhases (set by for20): Phases as configured, before a -20
	// session's single phase replaced it.
	stationPhases int
	// NotifyMaxDelayS: NotificationMaxDelay of the notifications to the EV
	// (rule notify_max_delay_s).
	NotifyMaxDelayS int `json:"notify_max_delay_s,omitempty"`
	// The operator command behind LimitA (engine bookkeeping, not encoded):
	// its id goes with the Charging Loop pair and comes back in the ack.
	CommandID   int64     `json:"-"`
	LimitSource string    `json:"-"`
	LimitUntil  time.Time `json:"-"`
	LimitPrio   int       `json:"-"`
	// ISO20: offer ISO 15118-20 AC in the handshake (ISO20_ENABLED; engine
	// setting, not stored). Offered only on a TLS 1.3 connection (ADR-004).
	ISO20 bool `json:"-"`
}

// EV data collected during the session; what partners and the UI care about.
type EVData struct {
	EVCCID         string   `json:"evcc_id,omitempty"`
	EnergyMode     *int     `json:"energy_transfer_mode,omitempty"`
	EAmountWh      *float64 `json:"e_amount_wh,omitempty"`
	DepartureTimeS *uint32  `json:"departure_time_s,omitempty"`
	EVMaxCurrentA  *float64 `json:"ev_max_current_a,omitempty"`
	EVMinCurrentA  *float64 `json:"ev_min_current_a,omitempty"`
	EVMaxVoltageV  *float64 `json:"ev_max_voltage_v,omitempty"`
	SoC            *int8    `json:"soc,omitempty"`
	// DIN 70121 (SoC read): DC_EVChargeParameter. Raw, each value in its own
	// field: the energy need is derived from them outside the engine (vehicle
	// history per EVCCID, decision 01.11.2026), never mixed with EAmount.
	EVEnergyRequestWh  *float64           `json:"ev_energy_request_wh,omitempty"`
	EVEnergyCapacityWh *float64           `json:"ev_energy_capacity_wh,omitempty"`
	EVMaxPowerW        *float64           `json:"ev_max_power_w,omitempty"`
	FullSoC            *int8              `json:"full_soc,omitempty"`
	BulkSoC            *int8              `json:"bulk_soc,omitempty"`
	ChargingProfile    []exi.ProfileEntry `json:"charging_profile,omitempty"`
	// ISO 15118-20 (ScheduleExchange, AC_ChargeLoop): the EV's energy
	// requests and limits; EAmountWh carries the target energy as well.
	EVMinPowerW      *float64 `json:"ev_min_power_w,omitempty"`
	EVTargetEnergyWh *float64 `json:"ev_target_energy_wh,omitempty"`
	EVMaxEnergyWh    *float64 `json:"ev_max_energy_wh,omitempty"`
	EVMinEnergyWh    *float64 `json:"ev_min_energy_wh,omitempty"`
	TargetSoC        *int8    `json:"target_soc,omitempty"`
	MinSoC           *int8    `json:"min_soc,omitempty"`
}

// State is everything the engine needs to continue a V2G session.
type State struct {
	Phase    Phase  `json:"phase"`
	Protocol string `json:"protocol,omitempty"` // namespace agreed in the handshake
	SchemaID int    `json:"schema_id"`
	// OffersISO2: the EV offered ISO 15118-2 in the handshake. After a DIN
	// session (the SoC read) such an EV is restarted for AC; one that offers
	// only DIN 70121 goes to basic charging on the station's PWM.
	OffersISO2 bool   `json:"offers_iso2,omitempty"`
	SessionID  string `json:"session_id,omitempty"` // hex, 8 bytes
	// Plug: the device's plug-in id this session runs in (ADR-003); set by
	// the engine from the device's messages, not used by the state machine.
	Plug string `json:"plug,omitempty"`
	// OfferedPhases: the phases offered in ServiceDiscoveryRes (1 or 3).
	OfferedPhases       int       `json:"offered_phases,omitempty"`
	TupleID             uint8     `json:"sa_schedule_tuple_id,omitempty"`
	EV                  EVData    `json:"ev"`
	StartedAt           time.Time `json:"started_at"`
	EndReason           string    `json:"end_reason,omitempty"`
	ChargingStatusCount int       `json:"charging_status_count"`
	// Charging Loop cache of the device: the EV's ChargingStatusReq as
	// received (hex; constant within a session) and the response last given
	// to the device for it. The device compares bytes, it decodes nothing.
	CLReq string `json:"cl_req,omitempty"`
	CLRes string `json:"cl_res,omitempty"`
	// EVSEMaxCurrent in the device's pair: lets the journal show what a
	// cached answer carried without decoding it.
	CLMaxCurrent *exi.PV `json:"cl_evse_max_current,omitempty"`
	// ISO 15118-20 (ADR-004, ADR-005). TLS: the device's transport to the EV
	// as reported when the connection opened ("" = TCP). CLReqBits: the
	// leading bits of CLReq the device compares (message type, session ID).
	// ControlMode: the selected one; SchedPowerW: the power in the schedule
	// given to the EV (Scheduled mode).
	TLS         string  `json:"tls,omitempty"`
	CLReqBits   int     `json:"cl_req_bits,omitempty"`
	ControlMode int     `json:"control_mode,omitempty"`
	SchedPowerW float64 `json:"sched_power_w,omitempty"`
	// LastTS: the highest header TimeStamp (microseconds of SECC time) given
	// to the EV in this session, by the server or, as the device reports it,
	// from the cache: every next one is higher (V2G20-1537).
	LastTS uint64 `json:"last_ts_us,omitempty"`
	// Reneg: the schedule renegotiation on the side stream (0x8101) in
	// progress: "" none, "schedule" (after AC_ChargeParameterDiscovery),
	// "delivery" (after ScheduleExchange). RenegPowerW: the power of the
	// schedule offered in it, in force after its PowerDelivery.
	Reneg       string  `json:"reneg,omitempty"`
	RenegPowerW float64 `json:"reneg_power_w,omitempty"`
	// SchedAnchorUS, RenegAnchorUS: the TimeAnchor (microseconds of SECC
	// time) of the schedule in force and of the one offered in a
	// renegotiation; the EV's power profile is checked against it.
	SchedAnchorUS uint64 `json:"sched_anchor_us,omitempty"`
	RenegAnchorUS uint64 `json:"reneg_anchor_us,omitempty"`
	// Standby: the EV paused drawing with PowerDelivery(Standby) and keeps
	// the loop; PowerDelivery(Start) takes it out (V2G20-1393, -2193).
	Standby bool `json:"standby,omitempty"`
	// ServiceReneg: the EV ended charging with SessionStop(ServiceRenegotiation)
	// and negotiates the service again from ServiceDiscovery, in the same
	// session (the station asked for it when its phases changed).
	ServiceReneg bool `json:"service_reneg,omitempty"`
	// MeterRequested: the EV set MeterInfoRequested; every loop answer then
	// carries MeterInfo (V2G20-1082) with MeterWh, the energy of this
	// digital session from the device's readings (updated by the engine).
	MeterRequested bool    `json:"meter_requested,omitempty"`
	MeterWh        float64 `json:"meter_wh,omitempty"`
	// CLRaised: the limit was below the EV's minimum and raised to it.
	CLRaised bool `json:"cl_raised,omitempty"`
	// CLBelowMin: what the station allows (its ceiling, its PWM) is below the
	// minimum the EV declared, so the EV is given 0, a pause of the server's,
	// instead of a current it would not take; the value is what was allowed.
	// nil: not the case.
	CLBelowMin *float64 `json:"cl_below_min,omitempty"`
}

func NewState(now time.Time) *State {
	return &State{Phase: PhaseAppHand, SchemaID: -1, StartedAt: now}
}

// Resume prepares the state of a connection the server has no session for
// (its state was lost with Valkey, ADR-002) when its first request is not a
// supportedAppProtocolReq: the protocol is told by the message itself, and
// the session goes on from SessionSetup. Then the normal step answers
//   - SessionSetupReq: a new session, OK_NewSessionEstablished (V2G2-756);
//   - any other request: FAILED_UnknownSession (V2G2-460) and the
//     connection is closed (V2G2-539); the EV starts a new session.
//
// False: the payload is a supportedAppProtocolReq (a new connection) or
// cannot be decoded at all; the state is left as it is.
func Resume(st *State, payload []byte) bool { return ResumePT(st, exi.PayloadEXI, payload) }

// ResumePT is Resume for a request of the given V2GTP payload type: an
// ISO 15118-20 request goes on from SessionSetup the same way (a new session,
// or FAILED_UnknownSession).
func ResumePT(st *State, pt uint16, payload []byte) bool {
	if IsISO20(pt) {
		if _, err := decode20(pt, "", false, payload); err == nil {
			st.Protocol, st.Phase = exi.NamespaceISO20AC, PhaseSessionSetup
			return true
		}
		return false
	}
	if _, err := exi.DecodeAppHand(payload); err == nil {
		return false
	}
	if _, err := exi.DecodeISO2(payload); err == nil {
		st.Protocol, st.Phase = exi.NamespaceISO2, PhaseSessionSetup
		return true
	}
	if _, err := exi.DecodeDIN(payload); err == nil {
		st.Protocol, st.Phase = exi.NamespaceDIN, PhaseSessionSetup
		return true
	}
	return false
}

// Result of one step.
type Result struct {
	// EXI to send back to the EV. Nil when nothing must be sent.
	EXI []byte
	// PT: the V2GTP payload type of EXI (0x8001; ISO 15118-20: 0x8002 or 0x8003).
	PT uint16
	// Response, decoded form of EXI (for the message journal / UI).
	Response any
	// Request, decoded form of the input.
	Request any
	// RequestType / ResponseType names, e.g. "ChargingStatusReq".
	RequestType, ResponseType string
	// Close: the session is over; the transport may close the TCP connection
	// after sending EXI.
	Close bool
	// Events worth publishing (session.started, ev data known, ...).
	Events []Event
}

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

// Env is what Step needs from the outside world.
type Env struct {
	Now    func() time.Time
	Random func([]byte) // fills session IDs
}

func DefaultEnv() Env {
	return Env{Now: time.Now, Random: func(b []byte) { _, _ = rand.Read(b) }}
}

const chargeServiceID = 1

// Step processes one EXI message (V2GTP payload type 0x8001) of the session.
func Step(st *State, cfg Config, env Env, payload []byte) (*Result, error) {
	return StepPT(st, cfg, env, exi.PayloadEXI, payload)
}

// StepPT processes one message of the given V2GTP payload type.
func StepPT(st *State, cfg Config, env Env, pt uint16, payload []byte) (*Result, error) {
	r, err := stepPT(st, cfg, env, pt, payload)
	if r != nil && r.PT == 0 {
		r.PT = exi.PayloadEXI
	}
	return r, err
}

func stepPT(st *State, cfg Config, env Env, pt uint16, payload []byte) (*Result, error) {
	if st.Phase == PhaseAppHand {
		if pt != exi.PayloadEXI {
			return nil, fmt.Errorf("payload type 0x%04x before the handshake", pt)
		}
		return stepAppHand(st, cfg, payload)
	}
	if st.Phase == PhaseEnded {
		return nil, fmt.Errorf("session already ended (%s)", st.EndReason)
	}
	if st.Protocol == exi.NamespaceISO20AC {
		if !IsISO20(pt) {
			return nil, fmt.Errorf("payload type 0x%04x in an ISO 15118-20 session", pt)
		}
		return stepISO20(st, cfg, env, pt, payload)
	}
	if pt != exi.PayloadEXI {
		return nil, fmt.Errorf("payload type 0x%04x in a %s session", pt, st.Protocol)
	}
	if st.Protocol == exi.NamespaceDIN {
		return stepDIN(st, cfg, env, payload)
	}
	if st.Protocol != exi.NamespaceISO2 {
		return nil, fmt.Errorf("protocol %q not supported by the engine yet", st.Protocol)
	}
	req, err := exi.DecodeISO2(payload)
	if err != nil {
		return nil, err
	}
	res, events := stepISO2(st, cfg, env, req)
	if req.Kind == exi.KindChargingStatus && res.ResponseCode == exi.RCOK {
		st.CLReq = hex.EncodeToString(payload)
	}
	out, err := exi.EncodeISO2Res(res)
	if err != nil {
		return nil, fmt.Errorf("encode %v: %w", res.Kind, err)
	}
	return &Result{
		EXI: out, Request: req, Response: res,
		RequestType: req.Type, ResponseType: res.Type,
		Close: st.Phase == PhaseEnded, Events: events,
	}, nil
}

func stepAppHand(st *State, cfg Config, payload []byte) (*Result, error) {
	protos, err := exi.DecodeAppHand(payload)
	if err != nil {
		return nil, err
	}
	// ISO 15118-20 AC first when it is enabled and the connection runs
	// TLS 1.3 (ADR-004), then ISO 15118-2 (AC), highest priority first; DIN
	// 70121 only when the EV offers neither (a DC-only EV: the SoC read, then
	// basic charging). A digital session is never left for a SoC read.
	best := -1
	order := []string{exi.NamespaceISO2, exi.NamespaceDIN}
	if iso20Offered(st, cfg) {
		order = append([]string{exi.NamespaceISO20AC}, order...)
	}
	major := map[string]uint32{exi.NamespaceISO20AC: 1, exi.NamespaceISO2: 2, exi.NamespaceDIN: 2}
	for _, ns := range order {
		for i, p := range protos {
			if p.Namespace == ns && p.Major == major[ns] {
				if best < 0 || p.Priority < protos[best].Priority {
					best = i
				}
			}
		}
		if best >= 0 {
			break
		}
	}
	type appHandRes struct {
		Type         string `json:"type"`
		ResponseCode string `json:"response_code"`
		SchemaID     *int   `json:"schema_id,omitempty"`
	}
	r := &Result{Request: map[string]any{"type": "supportedAppProtocolReq", "app_protocols": protos},
		RequestType: "supportedAppProtocolReq", ResponseType: "supportedAppProtocolRes"}
	if best < 0 {
		r.EXI, err = exi.EncodeAppHandRes(exi.AppHandFailedNoNegotiation, -1)
		r.Response = appHandRes{Type: r.ResponseType, ResponseCode: "Failed_NoNegotiation"}
		st.Phase, st.EndReason = PhaseEnded, "no supported protocol offered"
		r.Close = true
		return r, err
	}
	for _, q := range protos {
		if (q.Namespace == exi.NamespaceISO2 && q.Major == 2) || (q.Namespace == exi.NamespaceISO20AC && q.Major == 1) {
			st.OffersISO2 = true // an AC digital session exists for this EV
		}
	}
	p := protos[best]
	code, codeName := exi.AppHandOK, "OK_SuccessfulNegotiation"
	if p.Minor != 0 {
		code, codeName = exi.AppHandOKMinorDev, "OK_SuccessfulNegotiationWithMinorDeviation"
	}
	r.EXI, err = exi.EncodeAppHandRes(code, int(p.SchemaID))
	sid := int(p.SchemaID)
	r.Response = appHandRes{Type: r.ResponseType, ResponseCode: codeName, SchemaID: &sid}
	st.Protocol, st.SchemaID, st.Phase = p.Namespace, sid, PhaseSessionSetup
	return r, err
}

// allowed lists the requests accepted in each phase.
var allowed = map[Phase][]exi.Kind{
	PhaseSessionSetup:  {exi.KindSessionSetup},
	PhaseServiceDisc:   {exi.KindServiceDiscovery},
	PhasePaymentSel:    {exi.KindPaymentServiceSelection},
	PhaseAuthorization: {exi.KindAuthorization},
	PhaseChargeParam:   {exi.KindChargeParameterDiscovery},
	PhasePowerDelivery: {exi.KindChargeParameterDiscovery, exi.KindPowerDelivery},
	PhaseCharging:      {exi.KindChargingStatus, exi.KindPowerDelivery},
	PhaseStopped:       {exi.KindSessionStop, exi.KindChargeParameterDiscovery, exi.KindPowerDelivery},
}

func isAllowed(p Phase, k exi.Kind) bool {
	for _, a := range allowed[p] {
		if a == k {
			return true
		}
	}
	return false
}

func (st *State) sessionIDBytes() []byte {
	b, _ := hex.DecodeString(st.SessionID)
	return b
}

// Direct: an operator command (direct limit or activation) holds; it
// replaces the TxProfile / TxDefaultProfile.
func (cfg Config) Direct() bool { return cfg.CommandID != 0 || cfg.LimitA > 0 || cfg.LimitW > 0 }

// Limit: the limit in force as the control model sees it: the direct limit or
// else the profile, capped by the station maximum profile.
func (cfg Config) Limit() control.Limit {
	var l control.Limit
	fp := func(v float64) *float64 { return &v }
	if cfg.Direct() {
		if cfg.LimitA > 0 {
			l.A = fp(cfg.LimitA)
		}
		if cfg.LimitW > 0 {
			l.W = fp(cfg.LimitW)
		}
		l.Pause = cfg.LimitA <= 0 && cfg.LimitW <= 0
	} else {
		l.A, l.W, l.Pause = cfg.ProfA, cfg.ProfW, cfg.ProfPause
		l.ProfileID = cfg.ProfID
	}
	for _, c := range []struct {
		v    *float64
		dest **float64
	}{{cfg.CapA, &l.A}, {cfg.CapW, &l.W}, {cfg.StationA, &l.A}} {
		if c.v == nil {
			continue
		}
		if *c.v <= 0 {
			l.Pause = true
		}
		if *c.dest == nil || *c.v < **c.dest {
			*c.dest = fp(*c.v)
		}
	}
	if cfg.ProfPhases > 0 {
		l.Phases = &cfg.ProfPhases
	}
	return l
}

// Capped: the station's PWM (StationA) holds the EV below the limit the
// operator, the profiles or the ceiling would give (amps per phase over the
// station's phases). requested: the current without the station's PWM.
func (cfg Config) Capped() (requested, station float64, capped bool) {
	if cfg.StationA == nil {
		return 0, 0, false
	}
	free := cfg
	free.StationA = nil
	requested = free.effectiveCurrent()
	return requested, *cfg.StationA, *cfg.StationA < requested-0.05
}

// HasLimit: a limit, a profile or a pause is in force.
func (cfg Config) HasLimit() bool { return !cfg.Limit().Empty() }

// effectiveCurrent: the station's view, without a session: the ceiling
// lowered by the limit (watts over the station's phases); 0 in a pause.
func (cfg Config) effectiveCurrent() float64 {
	c := cfg.MaxCurrentA
	if a, ok := cfg.Limit().Current(cfg.phasesFor(nil), cfg.NominalVoltageV); ok && a < c {
		c = a
	}
	return c
}

// EffectiveCurrentA is the current the station allows now, without a
// session: the ceiling lowered by the limit; 0 in a pause.
func (cfg Config) EffectiveCurrentA() float64 { return cfg.effectiveCurrent() }

// CurrentFor: EVSEMaxCurrent for the session: the limit converted with the
// session's phases, raised to the EV's minimum if it is below it (0 stays 0,
// a pause), never above the ceiling or the station's PWM. raised: it was
// raised. When even that stays below the EV's declared minimum (EVMinCurrent),
// 0: the EV would not take it anyway, and a pause of the server's is known
// to the server (CurrentForEV tells it).
func (cfg Config) CurrentFor(st *State) (float64, bool) {
	a, raised, _ := cfg.CurrentForEV(st)
	return a, raised
}

// CurrentForEV is CurrentFor; below: the current allowed (> 0) that is still
// below the EV's minimum, so 0 is given; 0 when not the case. In a digital
// session there is no 6 A floor: only the EV's own minimum counts.
func (cfg Config) CurrentForEV(st *State) (a float64, raised bool, below float64) {
	a, raised = cfg.currentFor(st)
	if m := st.EV.EVMinCurrentA; m != nil && *m > 0 && a > 0 && a < *m-0.05 {
		return 0, false, a
	}
	return a, raised, 0
}

func (cfg Config) currentFor(st *State) (float64, bool) {
	a, ok := cfg.Limit().Current(cfg.phasesFor(st.EV.EnergyMode), cfg.NominalVoltageV)
	if !ok {
		return cfg.MaxCurrentA, false
	}
	// never above what the station's PWM offers, not even to reach the EV's
	// minimum: the station would not carry it
	ceiling := cfg.MaxCurrentA
	if cfg.StationA != nil && *cfg.StationA < ceiling {
		ceiling = *cfg.StationA
	}
	return control.ForEV(a, ceiling, st.EV.EVMinCurrentA)
}

// BasicCurrent: the limit for basic mode (PWM): raised to 6 A; pause: PWM off
// (X1). has false: no limit (the station's PWM).
func (cfg Config) BasicCurrent() (limit float64, pause, has bool) {
	if !cfg.HasLimit() {
		return 0, false, false
	}
	l, p := control.Basic(cfg.effectiveCurrent(), cfg.MaxCurrentA)
	return l, p, true
}

// offerPhases: phases offered to the EV now (ServiceDiscovery): the
// profile's number_phases or the rule phases_auto, within the station's.
func (cfg Config) offerPhases() int {
	if cfg.OfferBoth && cfg.Phases == 3 {
		return 3 // the fallback of the plug-in: both modes (phases.rejected)
	}
	l := cfg.Limit()
	return control.Phases(cfg.Phases, l.Phases, cfg.PhasesAuto, l, cfg.MaxCurrentA, cfg.NominalVoltageV, nil)
}

// SinglePhaseLeft: the session was offered one phase only on a three-phase
// station and ended before an energy transfer mode was agreed (the EV left
// after ServiceDiscovery, or asked for three phases and was refused). The
// next session of the plug-in is then offered both (ADR-006): an EV must
// pick from the offered modes (V2G2-476), but a faulty EV stack must not
// lose its digital session for it. stage: where it left.
func (st *State) SinglePhaseLeft(cfg Config) (stage string, left bool) {
	if st == nil || st.OfferedPhases != 1 || cfg.Phases != 3 || st.EV.EnergyMode != nil {
		return "", false
	}
	if st.EndReason == reasonThreePhaseRefused {
		return "charge_parameter_discovery", true // asked for three phases, refused
	}
	switch st.Phase {
	case PhasePaymentSel, PhaseAuthorization, PhaseChargeParam:
		return "service_discovery", true // left without asking for a mode
	case Phase20ServiceSelection:
		return "service_detail", true // -20: left without selecting a parameter set
	}
	return "", false
}

// reasonThreePhaseRefused: EndReason of a ChargeParameterDiscovery refused
// because the EV asked for three phases where one was offered.
const reasonThreePhaseRefused = "three-phase requested, one phase offered"

// OfferPhases: the phases a session starting now is offered.
func (cfg Config) OfferPhases() int { return cfg.offerPhases() }

// ceilingW: PMax of the schedule: the ceiling over the session's phases.
func (cfg Config) ceilingW(st *State) float64 {
	return cfg.MaxCurrentA * cfg.NominalVoltageV * float64(cfg.phasesFor(st.EV.EnergyMode))
}

func (cfg Config) phasesFor(mode *int) int {
	if mode != nil && *mode == exi.ModeACSingle {
		return 1
	}
	if cfg.Phases <= 0 {
		return 1
	}
	return cfg.Phases
}

func acStatus(r *exi.Response) {
	r.NotificationMaxDelay = 0
	r.EVSENotification = 0
	r.RCD = false
}

// notify: a notification to the EV with the delay of the rule
// notify_max_delay_s (V2G2-679, -680).
func notify(r *exi.Response, cfg Config, notification int) {
	r.EVSENotification = notification
	if notification != NotificationNone && cfg.NotifyMaxDelayS > 0 {
		r.NotificationMaxDelay = uint16(min(cfg.NotifyMaxDelayS, 65535))
	}
}

func stepISO2(st *State, cfg Config, env Env, q *exi.Request) (*exi.Response, []Event) {
	res := &exi.Response{Kind: q.Kind, SessionID: st.sessionIDBytes(), ResponseCode: exi.RCOK}
	var events []Event

	fail := func(rc int, reason string) (*exi.Response, []Event) {
		res.ResponseCode = rc
		st.Phase, st.EndReason = PhaseEnded, reason
		fillMandatory(res, cfg, st)
		return res, append(events, Event{Type: "session.failed", Data: map[string]any{"reason": reason, "request": q.Type}})
	}

	// Session ID check (V2G2-753 ff.): after SessionSetup every request must
	// carry the session's ID.
	if q.Kind != exi.KindSessionSetup && hex.EncodeToString(q.SessionID) != st.SessionID {
		return fail(exi.RCFailedUnknownSession, "unknown session id")
	}
	if !isAllowed(st.Phase, q.Kind) {
		if q.Kind == exi.KindUnknown {
			return fail(exi.RCFailed, "unknown message")
		}
		return fail(exi.RCFailedSequenceError, fmt.Sprintf("%s not allowed in %s", q.Type, st.Phase))
	}

	switch q.Kind {
	case exi.KindSessionSetup:
		sid := make([]byte, 8)
		env.Random(sid)
		st.SessionID = hex.EncodeToString(sid)
		res.SessionID = sid
		res.ResponseCode = exi.RCOKNewSession
		res.EVSEID = cfg.EVSEID
		ts := env.Now().Unix()
		res.Timestamp = &ts
		st.EV.EVCCID = hex.EncodeToString(q.EVCCID)
		st.Phase = PhaseServiceDisc
		events = append(events, Event{Type: "session.started", Data: map[string]any{"evcc_id": st.EV.EVCCID}})

	case exi.KindServiceDiscovery:
		res.PaymentOptions = []int{1} // ExternalPayment (EIM)
		res.ServiceID = chargeServiceID
		res.FreeService = true
		// The phases offered decide the EV's mode for the whole session
		// (V2G2-476, -741): one phase on a three-phase station lowers the
		// minimum and the maximum power without a contactor.
		st.OfferedPhases = cfg.offerPhases()
		res.EnergyModes = []int{exi.ModeACSingle}
		if st.OfferedPhases == 3 {
			res.EnergyModes = append(res.EnergyModes, exi.ModeACThree)
		}
		st.Phase = PhasePaymentSel

	case exi.KindPaymentServiceSelection:
		if q.SelectedPaymentOption == nil || *q.SelectedPaymentOption != 1 {
			return fail(exi.RCFailedPaymentSelection, "payment option other than ExternalPayment")
		}
		found := false
		for _, id := range q.SelectedServiceIDs {
			if id == chargeServiceID {
				found = true
			}
		}
		if !found {
			return fail(8, "charge service not selected") // FAILED_ServiceSelectionInvalid
		}
		st.Phase = PhaseAuthorization

	case exi.KindAuthorization:
		// Home charger, EIM, no operator: authorised at once.
		res.EVSEProcessing = 0 // Finished
		st.Phase = PhaseChargeParam

	case exi.KindChargeParameterDiscovery:
		if q.AC == nil || q.RequestedEnergyTransferMode == nil ||
			(*q.RequestedEnergyTransferMode != exi.ModeACSingle && *q.RequestedEnergyTransferMode != exi.ModeACThree) {
			return fail(exi.RCFailedWrongEnergyTransferMode, "DC or unknown energy transfer mode (AC only)")
		}
		offered := st.OfferedPhases
		if offered == 0 { // a state from before the phases were recorded
			offered = cfg.offerPhases()
		}
		if *q.RequestedEnergyTransferMode == exi.ModeACThree && offered != 3 {
			return fail(exi.RCFailedWrongEnergyTransferMode, reasonThreePhaseRefused)
		}
		m := *q.RequestedEnergyTransferMode
		st.EV.EnergyMode = &m
		ea := q.AC.EAmount.Float()
		mx := q.AC.EVMaxCurrent.Float()
		mn := q.AC.EVMinCurrent.Float()
		mv := q.AC.EVMaxVoltage.Float()
		st.EV.EAmountWh, st.EV.EVMaxCurrentA, st.EV.EVMinCurrentA, st.EV.EVMaxVoltageV = &ea, &mx, &mn, &mv
		st.EV.DepartureTimeS = q.DepartureTime
		res.EVSEProcessing = 0
		st.TupleID = 1
		res.Schedules = []exi.ScheduleTuple{schedule(cfg, st)}
		st.Phase = PhasePowerDelivery
		events = append(events, Event{Type: "session.ev_data", Data: st.EV})

	case exi.KindPowerDelivery:
		switch *q.ChargeProgress {
		case exi.ProgressStart:
			if st.Phase == PhaseCharging {
				return fail(exi.RCFailedSequenceError, "PowerDelivery(Start) while charging")
			}
			if *q.SAScheduleTupleID != st.TupleID {
				return fail(exi.RCFailedTariffSelectionInvalid, "unknown SAScheduleTupleID")
			}
			// V2G2-224, -478: a profile above PMax is refused.
			pmax := cfg.ceilingW(st)
			for _, e := range q.ChargingProfile {
				if e.MaxPower.Float() > pmax*1.001+1 {
					return fail(exi.RCFailedChargingProfileInvalid, fmt.Sprintf("charging profile above PMax (%.0f W > %.0f W)", e.MaxPower.Float(), pmax))
				}
			}
			st.EV.ChargingProfile = q.ChargingProfile
			st.Phase = PhaseCharging
			events = append(events, Event{Type: "charging.started"})
		case exi.ProgressStop:
			st.Phase = PhaseStopped
			events = append(events, Event{Type: "charging.stopped"})
		case exi.ProgressRenegotiate:
			st.Phase = PhaseChargeParam
		}

	case exi.KindChargingStatus:
		st.ChargingStatusCount++
		res.EVSEID = cfg.EVSEID
		res.SAScheduleTupleID = st.TupleID

	case exi.KindSessionStop:
		if q.ChargingSession != nil && *q.ChargingSession == 1 {
			st.EndReason = "paused by EV"
		} else {
			st.EndReason = "terminated by EV"
		}
		st.Phase = PhaseEnded
		events = append(events, Event{Type: "session.ended", Data: map[string]any{"reason": st.EndReason}})
	}
	fillMandatory(res, cfg, st)
	return res, events
}

// fillMandatory sets the fields every response of that type must carry, also
// on failure responses (V2G2-539: a FAILED response is still a complete one).
func fillMandatory(res *exi.Response, cfg Config, st *State) {
	switch res.Kind {
	case exi.KindSessionSetup:
		if res.EVSEID == "" {
			res.EVSEID = cfg.EVSEID
		}
	case exi.KindServiceDiscovery:
		if len(res.PaymentOptions) == 0 {
			res.PaymentOptions = []int{1}
			res.ServiceID = chargeServiceID
			res.EnergyModes = []int{exi.ModeACSingle}
		}
	case exi.KindChargeParameterDiscovery:
		v := exi.MakePV(cfg.NominalVoltageV, exi.UnitV, 0)
		a, _ := cfg.CurrentFor(st)
		c := exi.MakePV(a, exi.UnitA, 1)
		res.EVSENominalVoltage, res.EVSEMaxCurrent = &v, &c
		acStatus(res)
	case exi.KindPowerDelivery:
		acStatus(res)
	case exi.KindChargingStatus:
		if res.EVSEID == "" {
			res.EVSEID = cfg.EVSEID
		}
		res.SAScheduleTupleID = st.TupleID
		a, _ := cfg.CurrentFor(st)
		c := exi.MakePV(a, exi.UnitA, 1)
		res.EVSEMaxCurrent = &c
		acStatus(res)
	}
}

// schedule: one tuple, 24 h at the ceiling (ADR-006). The limit in force is
// EVSEMaxCurrent in every answer (at 5 % the only line current restriction
// the EV processes), so it can rise as well as fall without a renegotiation:
// a PMax at the limit of the moment would hold the EV below a later raise
// (V2G2-315, -673).
func schedule(cfg Config, st *State) exi.ScheduleTuple {
	day := uint32(86400)
	p := cfg.ceilingW(st)
	return exi.ScheduleTuple{ID: st.TupleID, Entries: []exi.PMaxEntry{
		{Start: 0, Duration: &day, PMax: exi.MakePV(p, exi.UnitW, 0)},
	}}
}

// EVSENotification values (ISO 15118-2, EVSENotificationType).
const (
	NotificationNone         = 0
	NotificationStopCharging = 1
)

// CachePair is what the device needs to answer the Charging Loop itself:
// the response to the session's ChargingStatusReq under the current limits,
// and the local termination scenario (three responses given in the order of
// the next cache misses: ChargingStatusRes with StopCharging, then
// PowerDeliveryRes, then SessionStopRes). Nil when the loop has not started.
func CachePair(st *State, cfg Config) (res []byte, term [][]byte, err error) {
	if st.CLReq == "" || st.Phase != PhaseCharging || st.Protocol == exi.NamespaceISO20AC {
		return nil, nil, nil
	}
	if res, err = chargingStatusRes(st, cfg, NotificationNone); err != nil {
		return nil, nil, err
	}
	a, raised, below := cfg.CurrentForEV(st)
	pv := exi.MakePV(a, exi.UnitA, 1)
	st.CLMaxCurrent, st.CLRaised, st.CLBelowMin = &pv, raised, nil
	if below > 0 {
		st.CLBelowMin = &below
	}
	stop, err := chargingStatusRes(st, cfg, NotificationStopCharging)
	if err != nil {
		return nil, nil, err
	}
	term = [][]byte{stop}
	for _, k := range []exi.Kind{exi.KindPowerDelivery, exi.KindSessionStop} {
		r := &exi.Response{Kind: k, SessionID: st.sessionIDBytes(), ResponseCode: exi.RCOK}
		fillMandatory(r, cfg, st)
		b, err := exi.EncodeISO2Res(r)
		if err != nil {
			return nil, nil, err
		}
		term = append(term, b)
	}
	return res, term, nil
}

// Pair is the Charging Loop pair the device gets (ADR-005), for either
// protocol version. ISO 15118-2: ReqBits is the whole request (constant
// within a session), the answers are given as they are (TS 0: no time stamp). ISO 15118-20: only the first ReqBits bits
// of the request are compared, and the device writes the current time at the
// bit offsets ResTS / TermTS before it sends an answer. Key identifies the
// answer without its time stamp (a new pair is sent only when it changes).
type Pair struct {
	// TS (ISO 15118-20): the time stamp of the pair's answers; the device
	// writes a higher one each time it answers (V2G20-1537).
	TS      uint64
	PT      uint16
	Res     []byte
	ResTS   int
	ReqBits int
	Term    [][]byte
	TermPT  []uint16
	TermTS  []int
	Key     string
}

// CachePairOf returns the session's pair, nil when the loop has not started
// (or the -20 loop request could not be made cachable).
func CachePairOf(st *State, cfg Config, now time.Time) (*Pair, error) {
	if st.CLReq == "" || st.Phase != PhaseCharging {
		return nil, nil
	}
	if st.Protocol == exi.NamespaceISO20AC {
		return pair20(st, cfg, now)
	}
	res, term, err := CachePair(st, cfg)
	if err != nil || res == nil {
		return nil, err
	}
	termPT := make([]uint16, len(term))
	for i := range termPT {
		termPT[i] = exi.PayloadEXI
	}
	return &Pair{PT: exi.PayloadEXI, Res: res, Term: term, TermPT: termPT,
		ReqBits: len(st.CLReq) / 2 * 8, Key: hex.EncodeToString(res)}, nil
}

func chargingStatusRes(st *State, cfg Config, notification int) ([]byte, error) {
	r := &exi.Response{Kind: exi.KindChargingStatus, SessionID: st.sessionIDBytes(), ResponseCode: exi.RCOK}
	fillMandatory(r, cfg, st)
	notify(r, cfg, notification)
	return exi.EncodeISO2Res(r)
}
