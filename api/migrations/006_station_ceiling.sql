-- SPDX-License-Identifier: Apache-2.0
-- Copyright Contributors to the project. See NOTICE.

-- Station ceiling in a digital session (ADR-006, 14.12.2026).
--
-- devices.station_max_a: the current the station offers by its own PWM in
-- the plug-in now (cp station.max_a, or station.duty by IEC 61851-1); cleared
-- with the unplug. devices.rated_a, devices.device_phases: the rating and
-- phases a device with its own charge controller reports with connect
-- (status). limits.applied_a: the current the device actually applied for a
-- basic-mode command (power ack), below limit_a when the station offers less.

ALTER TABLE public.devices ADD COLUMN station_max_a double precision;
ALTER TABLE public.devices ADD COLUMN rated_a double precision;
ALTER TABLE public.devices ADD COLUMN device_phases smallint;
ALTER TABLE public.limits ADD COLUMN applied_a double precision;
