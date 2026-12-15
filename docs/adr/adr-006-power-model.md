# ADR-006: The power model — ceiling, charging profiles, limit, pause, phases

- Status: accepted (29 November 2026); first part implemented (see "Scope of this change")
- Context documents: review of the control simplifications and the common plan for
  ISO 15118-2, ISO 15118-20 and basic mode (28 November 2026)

## Context

Until 0.1.x the engine had one control value: "a current limit for a time, never below
6 A". It came from the prototype, where limits went mostly through the PWM. Carried over
unchanged, it produced these faults:

1. The 6 A floor of IEC 61851-1 (10 % PWM duty) applied to digital sessions as well. At a
   5 % duty the EV processes only EVSEMaxCurrent; its own lower bound is EVMinCurrent, and
   0 is valid (a pause).
2. The PMaxSchedule given to the EV was fixed for 24 h at the limit in force at
   ChargeParameterDiscovery. The EV must keep to PMax (V2G2-315, V2G2-673), so a session
   started under a limit never got a later raise: an activation "up" did not reach it.
3. No schedule per device, no pause, no choice of phases.
4. Activations turned power into current with the default phases and 230 V, not with the
   phases of each session: a single-phase EV on a three-phase station got a third of the
   power asked for.

## Decision

One model per device, the same for every protocol; each protocol translates it.

**Ceiling.** The station limit (its PWM, `max_current_a`) lowered by the business rules
(`rated_current_a`, `install_max_current_a`); the phases of the station lowered by the rule
`phases`. Physical: it does not change with operator commands.

**Station ceiling in a digital session** (14.12.2026). The EV sees 5 % for the whole
digital session (decision 14.12.2026, as EVerest's `ac_enforce_hlc` for the home case), so
EVSEMaxCurrent (ISO 15118-20: the power) is all that limits it, and the server must never
give more than the station carries. Two parts:

- *Static ceiling* (`MaxCurrentA`): the lowest of `max_current_a`, the device's `rated_a`
  (status with `connect`, a device with its own charge controller), the rules
  `rated_current_a` and `install_max_current_a`. Phases: the lowest of the device's
  `phases`, the rule `phases` and the settings. PMax of the schedule; a limit above it is
  refused (422).
- *The station's own PWM* in this plug-in (`cp` `station.max_a`, or `station.duty` by IEC
  61851-1 Table A.8 when a device does not send it: 8–10 % → 6 A, 10–85 % → duty × 0.6,
  85–96 % → (duty − 64) × 2.5, 96–97 % → 80 A, 100 % → 0): a cap like the
  ChargingStationMaxProfile, not part of the static ceiling. The station keeps its PWM for
  the whole plug-in and may change it; a change gives the session a new loop answer at
  once. As a cap it leaves PMax at the static ceiling, so a later raise still reaches the
  EV (V2G2-315, -673); 0 (station at 100 %, no energy) is a pause; the raise to the EV's
  minimum never goes above it. A limit above it is accepted and held to it: event
  `limit.capped`, metric `engine_limit_capped_total`. `/v1/devices/{id}`: `station_max_a`
  (static), `station_pwm_a`, `rated_a`, `phases`, `ceiling_a`, `ceiling_source`; the power
  ack's `applied_a` in the limit.

**Below the EV's minimum** (15.12.2026). The minimum the EV declares (ISO 15118-2
EVMinCurrent, ISO 15118-20 EVMinimumChargePower) is the only lower bound in a digital
session; 6 A is the floor of the PWM only. A limit below it is still raised to it
(28.11.2026), but never above the ceiling or the station's PWM. When those are below the
minimum, the EV is given 0: it would not take the lower current anyway, and a pause of the
server's is known as one (event `limit.below_ev_min`, once when it starts; a raise of the
station's PWM or the ceiling gives a new loop answer at once). ISO 15118-20 Dynamic
follows the same rule for its target power. An EV may still take nothing although it may
(a full battery, its own schedule, a minimum higher than declared); it does not say so. The
engine sees it from the device's power on the loop samples: below `EV_NOT_DRAWING_W`
(100 W) for `EV_NOT_DRAWING_S` (60 s) while given more than 0, event `ev.not_drawing`,
metric `engine_ev_not_drawing_total`. Learning each EV's real minimum (per EVCCID) belongs
to the service layer, later.

ISO 15118-20 (preview) follows the same model; its parameter discovery takes the effective
current at that moment, as for the other limits.

**Charging profiles** — OCPP 2.0.1 Smart Charging, no new scheme (decision 28.11.2026):
`ChargingStationMaxProfile` caps everything; `TxProfile` (the current plug-in only,
removed when the EV is unplugged) overrides `TxDefaultProfile`; within a purpose the
highest stack level in force wins; kinds Absolute, Recurring (Daily, Weekly), Relative (from
the plug-in); periods with a limit in A per phase or W over the phases, 0 = pause, and
`number_phases`. API: `PUT/GET/DELETE /v1/devices/{id}/charging-profiles`,
`GET /v1/devices/{id}/composite-schedule`.

**Direct limit** (`POST /v1/devices/{id}/limit`, activations): on top of the stack for its
duration, in A or W; 0 = pause. It replaces the Tx/TxDefault profile in force; the station
maximum profile still caps it.

**Value for the EV:**

| | ISO 15118-2 | Basic mode (PWM) |
|---|---|---|
| Schedule (PMax) | the ceiling, 24 h | — |
| Limit in force | EVSEMaxCurrent in every Charging Loop answer (the cache pair) | PWM duty (`power/set`) |
| Limit in W | converted with the phases of the session and the nominal voltage | converted with the station's phases |
| 0 | EVSEMaxCurrent 0: pause within the session | PWM off, X1 (constant +12 V) |
| Above 0, below the EV's minimum | raised to the EV's minimum (EVMinCurrent), within the ceiling and the station's PWM; if those are below the minimum, 0 (`limit.below_ev_min`) | raised to 6 A |
| Phases | offered at the start of the session: `AC_single_phase_core` only, when the profile asks for one phase or `phases_auto` decides so; for the whole session (V2G2-476, -741) | not possible (the PWM does not tell phases) |

Why the raise to the EV minimum and no error (decision 28.11.2026): the EV chooses its level
within what is allowed and never draws more than told; its real minimum is not known to the
server, so a value below the minimum is no fault. The event says what was asked and what was
given (`raised_to_ev_min`).

Why PMax at the ceiling: at a 5 % duty EVSEMaxCurrent is the only line current restriction
the EV processes; a PMax at the limit of the moment caps every later raise.

**Phases.** `number_phases` of the period in force at the start of a session; without it the
rule `phases_auto` (one phase when the power allowed is below three phases at the EV's
minimum, 6 A assumed before the EV tells its own); without either the station's. In ISO
15118-2 a change while charging applies from the next session (decision 28.11.2026: a
restart of the session to change the phases is a workaround, not a function of the
standard). In ISO 15118-20 the change while charging goes through ServiceRenegotiation
(next part).

**Phases fallback** (29.11.2026). Every EV charges on one phase (many stations have only
one), and an EV must pick one of the offered modes (V2G2-476). An EV stack that does not —
one that ends the session after a one-phase ServiceDiscoveryRes, as the Josev EV simulator
does when its configured mode is not offered, or one that asks for three phases and is
refused — must not lose its digital charging for it. Such a session (offered one phase on a
three-phase station, ended before a mode was agreed) makes the rest of the plug-in offered
both modes (`devices.phases_both`, cleared with the plug-in); the feed gets `phases.rejected`
once per plug-in, with the stage and the EVCCID (facts per EV belong to the service layer).
Accepting a three-phase request after a one-phase offer is a workaround and waits for
stage 2 (EVerest's handling first).

**Principle** (decision 28.11.2026): the standard's own mechanisms first; workarounds (a
session restart for the phases in ISO 15118-2, breaking the CP line, E/F restarts) only
after stable operation, tested on EVs or taken from a trusted reference such as EVerest.

## Scope of this change (0.2.0, first part)

Implemented: the control package (`engine/internal/control`), PMax at the ceiling, limits in
A or W with 0 = pause and the raise to the EV minimum, phases offered from the profile and
`phases_auto`, the check of the EV's ChargingProfile against PMax (FAILED_ChargingProfileInvalid,
V2G2-224), NotificationMaxDelay from the rule `notify_max_delay_s`, charging profiles with
the composite schedule and a timer on each change, the TxProfile cleared on unplug,
activations in watts, the basic-mode pause (`power/set` `pause`, X1), the fleet generator
following the phases offered and the pause.

Next: the sleep pause (StopCharging, X1, wake-up B1→B2, resuming with OK_OldSessionJoined),
PMaxSchedule entries from the profiles with ReNegotiation, the same model in the
ISO 15118-20 branch (EVSEMinimumChargePower 0, GoToPause/Standby, Pause notification,
ServiceRenegotiation for the phases), the check that the EV keeps to the limit.

## Consequences

- Contracts change (**contract** in the changelog): `/v1` limits and activations (0, W),
  charging profiles; `power/set` `pause`; schema 004; the rules `phases_auto` and
  `notify_max_delay_s`; `limit.changed` data.
- A pause in basic mode is sent as `limit_a` 6 with `pause` (29.11.2026; first it was
  `limit_a` 0): a device without the `pause` field reads only `limit_a`, and 0 there means
  "limit cleared" — it would charge on the station's full PWM. With 6 it holds the PWM
  minimum; the pause stays unconfirmed and the feed gets `pause.unsupported` once per
  command. The pause in digital sessions needs no device change (EVSEMaxCurrent 0 in the
  pair).
- A limit in watts in basic mode is converted with the station's phases (the PWM does not
  tell the EV's): an EV on one phase of a three-phase station gets a third of it, never more;
  `limit.changed` carries `basic_phases`.
