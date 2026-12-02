# Roadmap

What the project intends to do, and not to do, over the next twelve months.
The order is the planned order; items carry no committed dates. The roadmap
is reviewed by the committers at every release and changes are made by pull
request to this file.

## Planned

| # | Item | What it gives |
|---|---|---|
| 1 | **Power model and charging schedule per device** ([ADR-006](docs/adr/adr-006-power-model.md)) | the operator's schedules as OCPP charging profiles (station maximum, default and per-plug-in, phases), pause as a limit of 0, no 6 A floor in digital sessions, the phases offered to the EV; the supply window as a dated entry ([#18](https://github.com/chargetronic/imatra.iso15118_server/issues/18): the OCPP use case). First part in 0.2.0; next: the sleep pause and resumption, PMax entries with renegotiation |
| 2 | **ISO 15118-20, AC charging (EIM)** — preview in 0.2.0, off by default (`ISO20_ENABLED`) | the second protocol version next to ISO 15118-2 in the same engine: AC with external identification, TLS 1.3, the charging schedule to the EV inside the session; next: tests on hardware and with vehicles, Amendment 1, the vehicle certificate check, Ed448, the rest of the power model (ServiceRenegotiation for the phases, Pause/Standby); EN ISO 15118-20:2022 is required for new and renovated charging points in the EU from 1 January 2027 (AFIR, Delegated Regulation (EU) 2025/656) |
| 3 | **Extension points** | documented interfaces for the state store, an event-bus adapter, the activation allocator and operator-defined attributes, with an example adapter |
| 4 | **Telemetry profiles** | less traffic for large fleets; per-device reporting rate |
| 5 | **Interoperability testing** with hardware devices and production vehicles | a public list of tested vehicles, supported use cases and known limitations |
| 6 | **Project maturity** | OpenSSF Best Practices badge (passing), a second maintainer |

## Done

* **First public release, 0.1.0** (18 November 2026): see [CHANGELOG.md](CHANGELOG.md).

## Not planned for this edition

These belong to the larger, commercial editions (see the README, "This
edition and what we commit to"), or are out of scope altogether.

* DC charging (ISO 15118-2 and -20), bidirectional power transfer (V2G), frequency
  containment reserve (it needs a local reaction to grid frequency).
* High availability of single components (broker cluster, Valkey replica,
  Postgres failover), several deployments under one management, automatic
  scaling, Kubernetes manifests.
* A streaming (push) API, a user interface.
* Protocol clients and adapters — OpenADR, OCPP, market and bus connectors.
  External systems connect through `/v1` and the event feed; such adapters
  are separate projects.

## Open

* **Plug & Charge.** The functions that can move to the server side are known
  and the architecture leaves room for them; they have to be built together
  with the certificate authorities. With the focus on residential charging it
  is not yet essential, so it stays open and may be added later as an
  extension.
