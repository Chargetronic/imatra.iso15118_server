# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
Changes to a contract (device protocol, registry and rules, database schema,
`/v1`, event types, settings, metrics) are marked **contract**.

## [Unreleased]

### Added

- ISO 15118-20: one or three phases as in ISO 15118-2. A session on a
  three-phase station is offered one phase at ServiceDetail when the profile
  in force asks for it (`number_phases: 1`) or the rule `phases_auto` picks
  it: single-phase parameter sets, and the powers, the loop and the cache
  pair count one phase. Before, -20 always offered the station's phases. An
  EV that leaves after ServiceDetail gets both modes for the rest of the
  plug-in (`phases.rejected`), as in -2.
- ISO 15118-20: a phase change during charging (a new profile with other
  `number_phases`, or the rule `phases_auto`) asks the EV for a service
  renegotiation (EVSENotification ServiceRenegotiation in the loop answer
  and the cache pair). The EV stops with PowerDelivery(Stop) and
  SessionStop(ServiceRenegotiation), goes back to ServiceDiscovery in the
  same session and is offered the new phases at ServiceDetail.
  ServiceDiscoveryRes now says ServiceRenegotiationSupported. **contract**
  (event types): `charging.stopped` and `charging.started` with
  `service_renegotiation` (the start also with `phases`). ISO 15118-2 keeps
  the change for the next session.

- ISO 15118-20: the EVPowerProfile of PowerDeliveryReq is checked against the
  offered schedule in Scheduled mode (V2G20-478, -1559): an entry above the
  schedule's power (per phase when the EV gives power per phase) or power
  outside its time span gets FAILED_EVPowerProfileInvalid; 5 s of clock skew
  are accepted. Dynamic profiles stay informative (V2G20-1070). As EVerest
  #3060.
- **contract** Event feed: `charging.stopped` with `standby` when an
  ISO 15118-20 EV goes to Standby, `charging.started` with `standby_exit` when
  it leaves it.
- **contract** Device protocol: `ctrl` `cred_check` with `binding_ver`. The
  engine sends it when it applies a registry message for a device, so a
  device connected to this deployment asks the service layer for its
  certificate at once instead of at its daily time. Metric
  `engine_registry_cred_check_total`.
- **contract** Device ↔ layer: retained `dev/<id>/cred/notify`
  `{"v":1,"binding_ver"}` from the layer; the device then sends `cred/req`.
- **contract** Station ceiling in a digital session (ADR-006): the server
  never gives the EV more than the station carries. Device protocol: `cp`
  `station.max_a` (the station's current by its PWM, IEC 61851-1 Table A.8;
  taken from `station.duty` when a device does not send it), `status`
  `rated_a` and `phases` with `connect`, power ack `applied_a`. The station's
  PWM caps EVSEMaxCurrent and the loop answer (ISO 15118-2 and -20), a change
  gives a new loop answer at once; the schedule stays at the static ceiling.
  Database: `devices.station_max_a`, `rated_a`, `device_phases`,
  `limits.applied_a` (migration 006). `/v1/devices/{id}`: `station_pwm_a`,
  `rated_a`, `phases`, `ceiling_a`, `ceiling_source`, `limit.applied_a`; a
  device's `rated_a` lowers the static limit (422 above it). Event
  `limit.capped`, metric `engine_limit_capped_total`.
- **contract** Below the EV's minimum (ADR-006): a limit below the minimum
  the EV declared is raised to it within the ceiling and the station's PWM;
  when those are below the minimum the EV is given 0 (event
  `limit.below_ev_min`) instead of a current it would not take. ISO
  15118-20 Dynamic: the same for the target power (a limit below the EV's
  minimum power is now raised to it). Event `ev.not_drawing` (metric
  `engine_ev_not_drawing_total`; `EV_NOT_DRAWING_S`, `EV_NOT_DRAWING_W`): an
  EV in its loop allowed a current takes none.

### Fixed

- ISO 15118-20: PowerDelivery(Start) after PowerDelivery(Standby) was
  answered FAILED_SequenceError; it now takes the EV out of Standby
  (V2G20-1393).
- ISO 15118-20: an EV that ends the session with SessionStop while being
  authorized is reported as a failed digital session (`v2g.ended` with
  `failed`), as EVerest #3070.

## [0.2.0-preview.1] - 2026-12-03

Pre-release. ISO 15118-2 AC is supported as in 0.1.0. ISO 15118-20 AC is a
**preview**: off by default (`ISO20_ENABLED`), not yet tested on hardware or
with production vehicles. The power model (ADR-006) changes how limits work.

### Breaking changes

- `/v1` limits and activations: a limit below 6 A is accepted (it was 422);
  it is raised to the EV's minimum in a digital session and to 6 A in basic
  mode; 0 is a pause, not "no limit". Limits may be given in watts.
- `power/set` has `pause`; a pause carries `limit_a` 6, so a device without
  `pause` holds the PWM minimum (the feed gets `pause.unsupported`).
- Database migrations 003–005 run at start; no downgrade.
- Event data: `limit.changed`, `command.applied`, `session.started`
  (`supersedes`), `v2g.started` (protocol `iso15118-20`), `ev.parameters`.
- Device protocol: the Charging Loop pair carries `pt`, `req_bits`, `term_pt`
  (and for ISO 15118-20 `kind`, `res_ts_bit`, `term_ts_bit`, `ts`); `Up.last_ts`.
  Devices that compare whole requests keep working for ISO 15118-2.
- Layer signing: `alg` `ecdsa-p521-sha512` (TLS 1.3).

### Known issues

- ISO 15118-20: no run on hardware or with production vehicles; no device
  firmware with TLS 1.3 yet; the vehicle certificate chain is not checked
  (ADR-004); Ed448 not supported (P-521 only); Amendment 1 (2026) not yet
  checked; the power model is ported in part (a pause gives 0 W; Pause /
  Standby and ServiceRenegotiation for the phases are next); one setting for
  the whole deployment.
- With the Josev EV simulator, the ISO 15118-20 schedule renegotiation, pause
  and MeterInfo are covered only by the engine's tests (test harness
  `ev/README.md`).
- From 0.1.0: no CRL in `PKI_MODE=own`; rate limits per gateway process; no
  published images (build from the sources).

### Key changes

- ISO 15118-20 AC (EIM), preview, next to ISO 15118-2 in the same engine; the
  Charging Loop cache with one device algorithm for both versions (ADR-005).
- Power model: limits in A or W, pause, no 6 A floor, the station's ceiling
  as the EV's schedule, phases, OCPP 2.0.1 charging profiles (ADR-006).
- Security: engine, projector and relay image (Debian 12) — `libpam-modules`
  CVE-2025-6020, `libzstd1` CVE-2026-124851 (#30); broker image (Alpine
  3.24) — openssl CVE-2026-107494, CVE-2026-124709, busybox CVE-2026-140044
  (#34); gorilla/websocket with the fix for GO-2026-6278 (#26).

### Other changes

In detail, by kind of change:

### Changed

- Power model ([ADR-006](docs/adr/adr-006-power-model.md)). **contract**
  - The schedule given to the EV (PMaxSchedule) is the station's ceiling,
    not the limit at ChargeParameterDiscovery: a raise of the limit now
    reaches a session started under a lower one (the EV keeps to PMax,
    V2G2-315). The limit in force is EVSEMaxCurrent in every Charging Loop
    answer, as before.
  - No 6 A floor for limits and activations: 0 is a pause; a value above 0
    but below the EV's minimum (EVMinCurrent) is raised to it in a digital
    session and to 6 A in basic mode. Limits and activation power levels
    may be given in watts (`limit_w`); a limit in watts is converted with
    the phases of each session, not the default phases and 230 V.
  - Basic mode: `power/set` has `pause` — the PWM off towards the EV (X1,
    constant +12 V); the device reports `cp` with out `X1`. A pause carries
    `limit_a` 6, not 0: a device that does not know `pause` holds the PWM
    minimum instead of reading 0 as "no limit"; the feed then gets
    `pause.unsupported`.
  - Phases fallback: an EV that leaves a one-phase offer (ends the session
    after ServiceDiscovery, or asks for three phases and is refused) is
    offered both phases for the rest of the plug-in; `phases.rejected` in the
    feed. Schema 005 (`devices.phases_both`).
  - Phases: only `AC_single_phase_core` is offered when the charging
    profile in force sets `number_phases` 1, or the new rule `phases_auto`
    decides so; a three-phase request is then refused
    (FAILED_WrongEnergyTransferMode, V2G2-476). Applies from the next
    session.
  - The EV's ChargingProfile above PMax is refused
    (FAILED_ChargingProfileInvalid, V2G2-224).
  - NotificationMaxDelay of StopCharging from the new rule
    `notify_max_delay_s` (default 60 s; was 0).
  - `limit.changed` data: `pause`, `limit_w` (with `basic_phases`: the phases a
    limit in watts is converted with in basic mode), `requested_w`, `offer_phases`,
    `profile_id`; `command.applied` (twin) carries what the session's EV was
    given and `raised_to_ev_min`.

### Added

- Charging profiles as in OCPP 2.0.1 Smart Charging:
  `PUT/GET/DELETE /v1/devices/{id}/charging-profiles` (ChargingStationMaxProfile,
  TxDefaultProfile, TxProfile; stack levels; Absolute, Recurring, Relative;
  periods in A or W with `number_phases`), `GET /v1/devices/{id}/composite-schedule`.
  The engine follows the composite schedule with a timer on each change; a
  TxProfile ends with its plug-in. **contract** (schema 004)
- Fleet generator: the simulated EV picks one of the energy transfer modes
  offered and follows a basic-mode pause.
- **ISO 15118-20, AC charging with external identification (EIM)**, preview, next to
  ISO 15118-2 in the same engine (ADR-004): SessionSetup to SessionStop, the
  Scheduled and the Dynamic control mode (the operator's limit is the target
  power in Dynamic, a schedule renegotiation on the side stream 0x8101 in
  Scheduled), MeterInfo when the EV asks for it, time stamps in microseconds
  of SECC time, the EV's energy requests and SoC in `ev.parameters`; in
  Scheduled the schedule carries a single-level PriceLevelSchedule
  (V2G20-2176). A full session with Josev 0.31.2 (Dynamic and Scheduled,
  TCP and TLS 1.3 with the vehicle certificate, loop answers from the cache)
  passes. The session record of an ISO 15118-20 session carries its
  protocol and mode (`iso15118-20-ac`). Checked
  against the text of ISO 15118-20:2022 (ADR-004); Amendment 1 not yet. Offered in the handshake before
  ISO 15118-2 only when `ISO20_ENABLED=true` and the device's connection to
  the EV runs TLS 1.3. Off by default. **contract** (setting)
- **Contract**, layer signing (`asyncapi-layer.yaml`): `alg`
  `ecdsa-p521-sha512` for TLS 1.3 to an ISO 15118-20 EV (CertificateVerify
  with the P-521 SECC key, SHA-512 digest); `ecdsa-p256-sha256` unchanged.
- **Contract**, device protocol: `Up.pt` / `Down.pt` carry the ISO 15118-20
  payload types 0x8002, 0x8003 and 0x8101; the Charging Loop pair has the kind
  `prefix` for ISO 15118-20 (ADR-005: prefix compare and the device's own
  64-bit time stamp, microseconds, in the cached answer, above the pair's
  `ts`); `Up.last_ts` reports the device's last one. One device algorithm for
  both versions: ISO 15118-2 pairs carry `pt`, `req_bits` (the whole request)
  and `term_pt` too, without time stamp offsets. Devices that do not know it send every loop
  request to the server.
- **Contract**, events: `v2g.started` protocol `iso15118-20`; `ev.parameters`
  fields `ev_min_power_w`, `ev_target_energy_wh`, `ev_max_energy_wh`,
  `ev_min_energy_wh`, `target_soc`, `min_soc`, `control_mode`.

### Fixed

- Broker image: the base image's packages are upgraded at build (openssl
  CVE-2026-107494, CVE-2026-124709; busybox CVE-2026-140044 in
  eclipse-mosquitto:2), as the gateway image already does.
- Device view: a limit the device confirmed could show as not confirmed
  (`limit_confirmed_at` null in `/v1/devices`) when the confirmation
  (`limit.applied`) reached the feed before the `limit.changed` of the same
  command; the engine writes them in different batches, and a device
  confirms within milliseconds. The projector now takes the confirmation
  from the command itself in that case.
- Session summaries: a limit applied after the device's plug-in id changed
  without an unplug was not counted (`limits_applied` 0), and the earlier
  plug-in ended "no unplug seen" only when the next one started
  ([#15](https://github.com/Chargetronic/imatra.iso15118_server/issues/15)).
  - Engine: a `plugged` with another plug-in id within `PLUG_REPEAT_S` is a
    new plug-in, not a repeat; its `session.started` carries `supersedes`
    (**contract**: event data, `api/schemas/events.v1.json`).
  - Projector: an event of a plug-in id without a summary opens it
    implicitly at the time of that event, the device's open plug-in ends
    `superseded`; a late `session.started` of the id joins the summary and
    takes the events waiting for it. A V2G session is not closed by an id
    change, only by the unplug.
  - Database: `session_summaries.implicit_start`, migration
    `003_implicit_plug_in.sql`; `/v1/sessions` returns it (**contract**).

## [0.1.0] - 2026-11-18

First public release: the server of one deployment for ISO 15118-2 AC
charging over a cloud-connected device, for fleets in the thousands.

### Breaking changes

None (first release).

### Known issues

- `PKI_MODE=own` keeps no certificate revocation list: a device is cut off by
  the block list (`PUT /v1/devices/{id}/block`), its certificate stays valid
  until it expires (`DEVICE_CERT_DAYS`, 365).
- The rate limits are per gateway process; a deployment runs one gateway.
- DIN 70121 is used only to read the state of charge; DC charging and Plug and
  Charge are not part of this release.
- No container images are published: build from the sources (`docker compose
  up -d --build`).
- Tested on Ubuntu 24.04 and 26.04 with Docker Engine 29.

### Key changes

- Engine: ISO 15118-2 AC (EIM), DIN 70121 state-of-charge read-out, IEC 61851-1
  PWM control; Charging Loop cache pairs on the device; command confirmation;
  staged group activations; several engine instances sharing the devices.
- Working state in Valkey; event stream to Postgres (relay) and operator tables
  (projector), rebuildable from the feed.
- Operator API `/v1` (OpenAPI 3.1): devices, sessions, limits, activations,
  device settings, local block, event feed with cursor; keys with rights and audit.
- Device admission by client certificate (CN = device id); own CA or the CA of
  a provisioning service; device registry from the service layer with the
  default behaviour on change of operator.
- Stated capacity measured: 5 000 devices with 3 200 sessions at once on
  2 dedicated vCPU (conditions in `docs/architecture.md`).
- Security, before the release (`docs/security-review.md`):
  - 26 vulnerabilities of the Go 1.24 standard library (govulncheck): the
    toolchain is Go 1.27; Caddy 2.10 → 2.11 with golang.org/x/net 0.62.0;
    alpine 3.20 → 3.24 and the base packages of the images;
  - the rate limits for requests with an operator key (per key and per
    address) did not apply; fixed in the gateway, checked by the negative tests;
  - a first key removed from `OPERATOR_API_KEYS` stayed active; it is now
    revoked at the next start of the API;
  - the deployment does not start with empty, example or short secrets.

### Other changes

- Business rules of devices (open set): rated and installation current,
  phases, meter quality, supply window.
- Gateway (Caddy) with TLS and rate limits; metrics and probes; fleet generator
  for load tests; export and import of a deployment.
- History kept to a retention period: telemetry, the twin journal and the V2G
  journal 30 days (`HISTORY_RETENTION_DAYS`, **contract**: settings).
- Load test kit (`loadtest/`): a generator on another host, fault injection,
  reports and tables of every run.
- Documentation: conceptual design (`docs/concept.md`) and the C4 model in
  draw.io (`docs/architecture/c4-model.drawio`: context, containers, engine
  components, deployment).
- Tests: Go unit tests against Valkey and Postgres; API tests against
  Postgres (`api/tests`); end-to-end scenarios T1–T7 in the test environment.
- Documentation: deployment guide (`docs/deployment.md`), operator's
  responsibilities (`docs/operator.md`), security review.

[Unreleased]: https://github.com/chargetronic/imatra.iso15118_server/compare/v0.2.0-preview.1...HEAD
[0.2.0-preview.1]: https://github.com/chargetronic/imatra.iso15118_server/releases/tag/v0.2.0-preview.1
[0.1.0]: https://github.com/chargetronic/imatra.iso15118_server/releases/tag/v0.1.0
