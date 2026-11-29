-- SPDX-License-Identifier: Apache-2.0
-- Copyright Contributors to the project. See NOTICE.

-- Phases fallback (ADR-006, 29.11.2026).
--
-- devices.phases_both: the plug-in now is offered one and three phases,
-- whatever the profile (number_phases) or the rule phases_auto says. Set by
-- the engine when an EV left a session in which it was offered one phase
-- only (it ended after ServiceDiscovery, or asked for three phases and was
-- refused: event phases.rejected); cleared with the plug-in (plugged /
-- unplugged).

ALTER TABLE public.devices ADD COLUMN phases_both boolean NOT NULL DEFAULT false;
