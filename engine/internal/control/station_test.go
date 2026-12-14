// SPDX-License-Identifier: Apache-2.0
// Copyright Contributors to the project. See NOTICE.

package control

import (
	"math"
	"testing"
)

func TestStationCurrent(t *testing.T) {
	for _, c := range []struct {
		duty float64
		a    float64
		ok   bool
	}{
		{0, 0, false}, {5, 0, false}, {7.9, 0, false},
		{8, 6, true}, {9.9, 6, true}, {10, 6, true}, {16.6, 9.96, true},
		{53.3, 31.98, true}, {85, 51, true}, {85.1, 52.75, true}, {90, 65, true},
		{96, 80, true}, {96.5, 80, true}, {97, 80, true}, {97.1, 0, false},
		{100, 0, true},
	} {
		a, ok := StationCurrent(c.duty)
		if ok != c.ok || math.Abs(a-c.a) > 1e-9 {
			t.Errorf("duty %v: got %v %v, want %v %v", c.duty, a, ok, c.a, c.ok)
		}
	}
}
