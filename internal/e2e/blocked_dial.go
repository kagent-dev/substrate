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

import "strings"

// IsBlockedUpstreamDial reports whether an egress gateway response shows that
// its dial to the target never completed, as when a NetworkPolicy drops the
// SYN packets.
//
// Envoy and AgentGateway return 502, 503 or 504 with "connection timeout",
// "connection timed out" or "upstream connect error". AgentGateway's request
// deadline and its connect timeout are close enough that either can fire
// first, so it may instead return 504 with the body "request timeout". A
// target that accepted the connection would have answered long before that
// deadline. Envoy's "upstream request timeout" is not accepted: Envoy sends it
// after a connected upstream stops responding.
func IsBlockedUpstreamDial(status, body string) bool {
	switch status {
	case "502", "503", "504":
	default:
		return false
	}
	if strings.Contains(body, "connection timeout") ||
		strings.Contains(body, "connection timed out") ||
		strings.Contains(body, "upstream connect error") {
		return true
	}
	return status == "504" && strings.TrimSpace(body) == "request timeout"
}
