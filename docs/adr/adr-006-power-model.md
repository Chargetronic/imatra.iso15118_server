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
| Above 0, below the EV's minimum | raised to the EV's minimum (EVMinCurrent) | raised to 6 A |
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
- A device without the `pause` field in its firmware treats a pause as "limit cleared" in
  basic mode: it charges on the station PWM. The pause in digital sessions needs no device
  change (EVSEMaxCurrent 0 in the pair).
