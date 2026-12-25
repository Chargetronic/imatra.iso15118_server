// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package events

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/secc"
)

// The plug-in id goes into the feed data; the event's own data is not changed.
func TestPayloadPlug(t *testing.T) {
	d := map[string]any{"cp": "B"}
	p := Event{Type: SessionStarted, Plug: "a1b2c3d4-3", Data: d}.Payload().(map[string]any)
	if p["plug"] != "a1b2c3d4-3" || p["cp"] != "B" {
		t.Fatalf("payload %v", p)
	}
	if _, has := d["plug"]; has {
		t.Fatal("the event's data was changed")
	}
	if got := (Event{Data: d}).Payload(); got.(map[string]any)["plug"] != nil {
		t.Fatalf("no plug: %v", got)
	}
	type s struct {
		A int `json:"a"`
	}
	b, _ := json.Marshal(Event{Plug: "x-1", Data: s{7}}.Payload())
	if string(b) != `{"a":7,"plug":"x-1"}` {
		t.Fatalf("struct data: %s", b)
	}
}

// ISO 15118-20 Standby: the flags of the step's charging events reach the feed.
func TestFromStepStandby(t *testing.T) {
	st := &secc.State{}
	out := FromStep("dev-1", "s1", st, []secc.Event{
		{Type: "charging.stopped", Data: map[string]any{"standby": true}},
		{Type: "charging.started", Data: map[string]any{"standby_exit": true}},
		{Type: "charging.started"},
	}, time.Unix(0, 0))
	if len(out) != 3 || out[0].Type != ChargingStopped || out[0].Data.(map[string]any)["standby"] != true ||
		out[1].Type != ChargingStarted || out[1].Data.(map[string]any)["standby_exit"] != true ||
		len(out[2].Data.(map[string]any)) != 0 {
		t.Fatalf("feed %+v", out)
	}
}
