// Copyright 2026 The Agent Substrate Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package e2e

import "testing"

func TestIsBlockedUpstreamDial(t *testing.T) {
	for _, tt := range []struct {
		status, body string
		want         bool
	}{
		{"503", "connection timed out", true},
		{"503", "upstream connect error or disconnect/reset before headers", true},
		{"504", "connection timeout", true},
		// AgentGateway's request deadline fired before its connect timeout.
		{"504", "request timeout", true},
		{"504", "request timeout\n", true},
		// Envoy sends this after a connected upstream stops responding.
		{"504", "upstream request timeout", false},
		{"503", "request timeout", false},
		{"200", "ok", false},
		{"400", "Client sent an HTTP request to an HTTPS server.", false},
		{"502", "request failed: EOF", false},
		{"403", "connection timed out", false},
	} {
		if got := IsBlockedUpstreamDial(tt.status, tt.body); got != tt.want {
			t.Errorf("IsBlockedUpstreamDial(%q, %q) = %v, want %v", tt.status, tt.body, got, tt.want)
		}
	}
}
