# SPDX-License-Identifier: Apache-2.0
# Copyright Contributors to the project. See NOTICE.

"""Charging profiles (ADR-006): the operator's schedules, as in OCPP 2.0.1 Smart Charging.

The same model and field names as OCPP (snake case): a ChargingStationMaxProfile caps everything,
a TxProfile (the current plug-in only; removed when the EV is unplugged) overrides a
TxDefaultProfile, the highest stack level of a purpose wins, a period limit of 0 is a pause,
number_phases asks for one or three phases (offered to the EV at the start of a session).
The direct limit (POST /v1/devices/{id}/limit) sits on top of the stack.

Like SetChargingProfile, a profile replaces the one with the same id, and the one with the same
purpose and stack level. The engine computes the composite schedule (GET .../composite-schedule)
and follows it: in a digital session as EVSEMaxCurrent in every Charging Loop answer (the schedule
given to the EV is the station's ceiling, so the limit can rise as well as fall), in basic mode
as the PWM (6 A at least; 0: PWM off, X1).
"""
from datetime import datetime

from fastapi import APIRouter, Depends, HTTPException, Query
from pydantic import BaseModel, Field, model_validator

from . import db
from .auth import audit, need
from .v1_routes import _device, _json

router = APIRouter(prefix="/v1", tags=["charging profiles"])

PURPOSES = ("ChargingStationMaxProfile", "TxDefaultProfile", "TxProfile")
KINDS = ("Absolute", "Recurring", "Relative")
RECURRENCE_S = {"Daily": 86400, "Weekly": 7 * 86400}


class Period(BaseModel):
    start_period: int = Field(..., ge=0, description="seconds from the start of the schedule")
    limit: float = Field(..., ge=0, description="in charging_rate_unit; 0 = pause")
    number_phases: int | None = Field(None, description="1 or 3: phases offered to the EV at the start "
                                      "of a session (within the station's)")

    @model_validator(mode="after")
    def phases(self):
        if self.number_phases not in (None, 1, 3):
            raise ValueError("number_phases: 1 or 3")
        return self


class ChargingSchedule(BaseModel):
    start_schedule: datetime | None = Field(None, description="Absolute and Recurring: start (UTC)")
    duration: int | None = Field(None, gt=0, description="seconds; none: open-ended")
    charging_rate_unit: str = Field(..., pattern="^(A|W)$", description="A per phase or W over the phases")
    min_charging_rate: float | None = Field(None, ge=0, description="informative (OCPP); the engine uses "
                                            "the EV's own minimum")
    charging_schedule_period: list[Period] = Field(..., min_length=1, max_length=1024)

    @model_validator(mode="after")
    def periods(self):
        ps = self.charging_schedule_period
        if ps[0].start_period != 0:
            raise ValueError("the first period starts at 0")
        if any(b.start_period <= a.start_period for a, b in zip(ps, ps[1:])):
            raise ValueError("periods in rising start_period")
        if self.start_schedule is not None and self.start_schedule.tzinfo is None:
            raise ValueError("start_schedule with a time zone (UTC)")
        return self


class ChargingProfile(BaseModel):
    id: int = Field(..., ge=1, description="the operator's id of the profile (per device)")
    stack_level: int = Field(0, ge=0, le=99)
    charging_profile_purpose: str
    charging_profile_kind: str
    recurrency_kind: str | None = None
    valid_from: datetime | None = None
    valid_to: datetime | None = None
    charging_schedule: ChargingSchedule

    @model_validator(mode="after")
    def check(self):
        if self.charging_profile_purpose not in PURPOSES:
            raise ValueError(f"charging_profile_purpose: one of {', '.join(PURPOSES)}")
        k, s = self.charging_profile_kind, self.charging_schedule
        if k not in KINDS:
            raise ValueError(f"charging_profile_kind: one of {', '.join(KINDS)}")
        if k in ("Absolute", "Recurring") and s.start_schedule is None:
            raise ValueError(f"a {k} profile needs start_schedule")
        if k == "Recurring":
            if self.recurrency_kind not in RECURRENCE_S:
                raise ValueError("recurrency_kind: Daily or Weekly")
            if s.duration and s.duration > RECURRENCE_S[self.recurrency_kind]:
                raise ValueError("duration longer than the recurrence")
        elif self.recurrency_kind is not None:
            raise ValueError("recurrency_kind only with a Recurring profile")
        if k == "Relative" and self.charging_profile_purpose == "ChargingStationMaxProfile":
            raise ValueError("a ChargingStationMaxProfile cannot be Relative")
        if self.valid_from and self.valid_to and self.valid_to <= self.valid_from:
            raise ValueError("valid_to before valid_from")
        return self


def _schedule_json(s: ChargingSchedule) -> str:
    return s.model_dump_json(exclude_none=True)


@router.put("/devices/{device_id}/charging-profiles", tags=["commands"],
            summary="Set a charging profile (OCPP SetChargingProfile)")
def set_profile(device_id: str, body: ChargingProfile, who: str = Depends(need("control"))):
    """Replaces the profile with the same id and the one with the same purpose and stack level.
    A TxProfile needs an EV plugged in and ends with that plug-in."""
    req = body.model_dump(mode="json", exclude_none=True)
    with db.connect() as conn:
        try:
            _device(conn, device_id)
            if body.charging_profile_purpose == "TxProfile":
                plugged = conn.execute("SELECT plugged_at FROM devices WHERE device_id = %s",
                                       (device_id,)).fetchone()[0]
                if plugged is None:
                    raise HTTPException(409, "a TxProfile needs an EV plugged in (OCPP: a transaction)")
        except HTTPException as e:
            audit(who, "profile.set", e.status_code, device_id, request=req)
            raise
        with conn.transaction():
            replaced = conn.execute(
                "DELETE FROM charging_profiles WHERE device_id = %s AND (profile_id = %s "
                "OR (purpose = %s AND stack_level = %s)) RETURNING profile_id",
                (device_id, body.id, body.charging_profile_purpose, body.stack_level)).fetchall()
            conn.execute(
                "INSERT INTO charging_profiles (device_id, profile_id, stack_level, purpose, kind, recurrency_kind, "
                "valid_from, valid_to, schedule, source) VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
                (device_id, body.id, body.stack_level, body.charging_profile_purpose, body.charging_profile_kind,
                 body.recurrency_kind, body.valid_from, body.valid_to, _schedule_json(body.charging_schedule), who))
            conn.execute("SELECT pg_notify('limits', %s)", (device_id,))
    audit(who, "profile.set", 200, device_id, request=req)
    return {"device_id": device_id, "id": body.id, "status": "accepted",
            "replaced": [r[0] for r in replaced if r[0] != body.id]}


def _row(r) -> dict:
    out = {"id": r[0], "stack_level": r[1], "charging_profile_purpose": r[2], "charging_profile_kind": r[3],
           "charging_schedule": r[7], "source": r[8], "created_at": _json(r[9])}
    if r[4]:
        out["recurrency_kind"] = r[4]
    if r[5]:
        out["valid_from"] = _json(r[5])
    if r[6]:
        out["valid_to"] = _json(r[6])
    return out


@router.get("/devices/{device_id}/charging-profiles", summary="The device's charging profiles (OCPP GetChargingProfiles)")
def get_profiles(device_id: str, purpose: str | None = Query(None), who: str = Depends(need("read"))):
    with db.connect() as conn:
        _device(conn, device_id)
        rows = conn.execute(
            "SELECT profile_id, stack_level, purpose, kind, recurrency_kind, valid_from, valid_to, schedule, source, "
            "created_at FROM charging_profiles WHERE device_id = %s AND (%s::text IS NULL OR purpose = %s) "
            "ORDER BY purpose, stack_level DESC", (device_id, purpose, purpose)).fetchall()
    return {"device_id": device_id, "profiles": [_row(r) for r in rows]}


@router.delete("/devices/{device_id}/charging-profiles", tags=["commands"],
               summary="Clear charging profiles (OCPP ClearChargingProfile)")
def clear_profiles(device_id: str, id: int | None = Query(None, description="one profile by id"),
                   purpose: str | None = Query(None), stack_level: int | None = Query(None, ge=0, le=99),
                   who: str = Depends(need("control"))):
    """Without parameters: every profile of the device. Otherwise those matching all given."""
    req = {"id": id, "purpose": purpose, "stack_level": stack_level}
    with db.connect() as conn:
        try:
            _device(conn, device_id)
            if purpose is not None and purpose not in PURPOSES:
                raise HTTPException(422, f"purpose: one of {', '.join(PURPOSES)}")
        except HTTPException as e:
            audit(who, "profile.clear", e.status_code, device_id, request=req)
            raise
        with conn.transaction():
            n = conn.execute(
                "DELETE FROM charging_profiles WHERE device_id = %s AND (%s::bigint IS NULL OR profile_id = %s) "
                "AND (%s::text IS NULL OR purpose = %s) AND (%s::int IS NULL OR stack_level = %s)",
                (device_id, id, id, purpose, purpose, stack_level, stack_level)).rowcount
            conn.execute("SELECT pg_notify('limits', %s)", (device_id,))
    audit(who, "profile.clear", 200, device_id, request=req)
    return {"device_id": device_id, "cleared": n, "status": "accepted"}


@router.get("/devices/{device_id}/composite-schedule",
            summary="The composite schedule (OCPP GetCompositeSchedule), as the engine computed it last")
def composite(device_id: str, who: str = Depends(need("read"))):
    """24 h from computed_at: consecutive entries with limit_a / limit_w (caps; both apply), pause,
    number_phases and the profile in force. The direct limit is not part of it (see GET /v1/devices/{id})."""
    with db.connect() as conn:
        _device(conn, device_id)
        r = conn.execute("SELECT computed_at, entries FROM device_composite WHERE device_id = %s",
                         (device_id,)).fetchone()
        n = conn.execute("SELECT count(*) FROM charging_profiles WHERE device_id = %s", (device_id,)).fetchone()[0]
    if not r or n == 0:
        return {"device_id": device_id, "computed_at": None, "entries": []}
    return {"device_id": device_id, "computed_at": _json(r[0]), "entries": r[1]}
