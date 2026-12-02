-- SPDX-License-Identifier: Apache-2.0
-- Copyright Contributors to the project. See NOTICE.

-- Power model (ADR-006, 29.11.2026).
--
-- limits: a limit of 0 is a pause (the 6 A floor was the PWM rule of IEC
-- 61851-1 applied to digital sessions too); a limit may be given in watts
-- (limit_w, over the session's phases: converted by the engine with the
-- phases of each session), then limit_a is 0.
--
-- charging_profiles: the operator's schedules, OCPP 2.0.1 Smart Charging
-- (ChargingStationMaxProfile, TxDefaultProfile, TxProfile; stack levels;
-- Absolute / Recurring / Relative). One profile per (device, id); a new one
-- with the purpose and stack level of another replaces it (OCPP).
--
-- devices.plugged_at: start of the plug-in now (NULL: no EV plugged in), set
-- by the engine on the device's plugged / unplugged; a Relative profile
-- starts there, a TxProfile needs it.
--
-- device_composite: the composite schedule the engine computed last (24 h),
-- for GET /v1/devices/{id}/composite-schedule.

ALTER TABLE public.limits DROP CONSTRAINT limits_limit_a_check;
ALTER TABLE public.limits ADD CONSTRAINT limits_limit_a_check CHECK (limit_a >= 0);
ALTER TABLE public.limits ADD COLUMN limit_w numeric(9,1);
ALTER TABLE public.limits ADD CONSTRAINT limits_limit_w_check CHECK (limit_w IS NULL OR limit_w >= 0);

CREATE TABLE public.charging_profiles (
    device_id text NOT NULL REFERENCES public.devices(device_id) ON DELETE CASCADE,
    profile_id bigint NOT NULL,
    stack_level smallint NOT NULL CHECK (stack_level BETWEEN 0 AND 99),
    purpose text NOT NULL CHECK (purpose IN ('ChargingStationMaxProfile', 'TxDefaultProfile', 'TxProfile')),
    kind text NOT NULL CHECK (kind IN ('Absolute', 'Recurring', 'Relative')),
    recurrency_kind text CHECK (recurrency_kind IN ('Daily', 'Weekly')),
    valid_from timestamptz,
    valid_to timestamptz,
    schedule jsonb NOT NULL,
    source text NOT NULL DEFAULT 'operator',
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, profile_id)
);
CREATE UNIQUE INDEX charging_profiles_slot ON public.charging_profiles (device_id, purpose, stack_level);

CREATE TABLE public.device_composite (
    device_id text PRIMARY KEY REFERENCES public.devices(device_id) ON DELETE CASCADE,
    computed_at timestamptz NOT NULL,
    entries jsonb NOT NULL
);

ALTER TABLE public.devices ADD COLUMN plugged_at timestamptz;
