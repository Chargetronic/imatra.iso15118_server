// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package main

import (
	"encoding/json"
	"testing"

	"github.com/chargetronic/imatra.iso15118_server/engine/internal/tunnel"
)

func TestCredCheck(t *testing.T) {
	rc := &recClient{}
	e := &engine{client: rc}
	e.credCheck("dev-01", 13)
	if len(rc.topics) != 1 || rc.topics[0] != "dev/dev-01/ctrl" {
		t.Fatalf("published %v", rc.topics)
	}
	var c tunnel.Ctrl
	if err := json.Unmarshal(rc.payloads[0].([]byte), &c); err != nil {
		t.Fatal(err)
	}
	if c.V != tunnel.Version || c.Cmd != "cred_check" || c.BindingVer != 13 || c.TSrv == 0 || c.TTLS != 0 {
		t.Fatalf("ctrl %+v", c)
	}
	(&engine{}).credCheck("dev-01", 14) // no client: nothing, no panic
}
