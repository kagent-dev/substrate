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

package dns

import (
	"net"
	"sync/atomic"
	"testing"

	"golang.org/x/net/dns/dnsmessage"

	"go.ate.dev/substrate/internal/proto/ateletpb"
)

// httpPolicy supplies an egress policy with one http rule for hostnames.
func httpPolicy(hostnames ...string) staticPolicy {
	return staticPolicy{policy: &ateletpb.EgressPolicy{Rules: []*ateletpb.EgressRule{{
		Http: &ateletpb.EgressDestinations{Hostnames: hostnames},
	}}}}
}

// checkStaticHostAddress checks that the reply p is parsing, past its header,
// repeats the question q and answers it with staticHostAddress alone.
func checkStaticHostAddress(t *testing.T, p *dnsmessage.Parser, q dnsmessage.Question) {
	t.Helper()
	questions, err := p.AllQuestions()
	if err != nil {
		t.Fatalf("parsing questions: %v", err)
	}
	if len(questions) != 1 || questions[0] != q {
		t.Errorf("questions = %+v, want [%+v]", questions, q)
	}
	answers, err := p.AllAnswers()
	if err != nil {
		t.Fatalf("parsing answers: %v", err)
	}
	if len(answers) != 1 {
		t.Fatalf("answers = %+v, want one A record", answers)
	}
	a, ok := answers[0].Body.(*dnsmessage.AResource)
	if !ok {
		t.Fatalf("answer record = %T, want *dnsmessage.AResource", answers[0].Body)
	}
	if a.A != [4]byte{192, 0, 0, 8} {
		t.Errorf("A = %v, want 192.0.0.8", a.A)
	}
	if answers[0].Header.Name != q.Name {
		t.Errorf("answer name = %v, want %v", answers[0].Header.Name, q.Name)
	}
}

func TestDNSHandlerAnswersStaticHosts(t *testing.T) {
	allowed := httpPolicy("llm.internal", "mcp.internal")
	tests := []struct {
		name   string
		policy PolicySource
		qname  string
		qtype  dnsmessage.Type
		// wantKind is actionReply unless set.
		wantKind  actionKind
		wantRCode dnsmessage.RCode
		// static is the relay's static hosts; llm.internal and mcp.internal
		// unless set.
		static []string
		// wantAddress is whether the reply carries the static host address.
		// Any other reply must carry no answer and must not be cached.
		wantAddress bool
	}{
		{
			name:        "A for an allowed static host",
			policy:      allowed,
			qname:       "llm.internal.",
			qtype:       dnsmessage.TypeA,
			wantRCode:   dnsmessage.RCodeSuccess,
			wantAddress: true,
		},
		{
			name:        "A for the other allowed static host",
			policy:      allowed,
			qname:       "mcp.internal.",
			qtype:       dnsmessage.TypeA,
			wantRCode:   dnsmessage.RCodeSuccess,
			wantAddress: true,
		},
		{
			name:        "A in mixed case",
			policy:      allowed,
			qname:       "LLM.Internal.",
			qtype:       dnsmessage.TypeA,
			wantRCode:   dnsmessage.RCodeSuccess,
			wantAddress: true,
		},
		{
			name:        "A for a static host a wildcard allows",
			policy:      httpPolicy("*"),
			qname:       "llm.internal.",
			qtype:       dnsmessage.TypeA,
			wantRCode:   dnsmessage.RCodeSuccess,
			wantAddress: true,
		},
		{
			name:      "AAAA for an allowed static host has no record",
			policy:    allowed,
			qname:     "llm.internal.",
			qtype:     dnsmessage.TypeAAAA,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "TXT for an allowed static host has no record",
			policy:    allowed,
			qname:     "mcp.internal.",
			qtype:     dnsmessage.TypeTXT,
			wantRCode: dnsmessage.RCodeSuccess,
		},
		{
			name:      "static host the policy does not list",
			policy:    httpPolicy("example.com"),
			qname:     "llm.internal.",
			qtype:     dnsmessage.TypeA,
			wantRCode: dnsmessage.RCodeNameError,
		},
		{
			name:      "static host listed without the other",
			policy:    httpPolicy("llm.internal"),
			qname:     "mcp.internal.",
			qtype:     dnsmessage.TypeA,
			wantRCode: dnsmessage.RCodeNameError,
		},
		{
			name:      "static host without a policy",
			policy:    staticPolicy{},
			qname:     "llm.internal.",
			qtype:     dnsmessage.TypeA,
			wantRCode: dnsmessage.RCodeNameError,
		},
		{
			name:     "allowed name that is not a static host is forwarded",
			policy:   allowed,
			static:   []string{"mcp.internal"},
			qname:    "llm.internal.",
			qtype:    dnsmessage.TypeA,
			wantKind: actionForward,
		},
		{
			name:     "subdomain of a static host is forwarded",
			policy:   httpPolicy("*.llm.internal"),
			qname:    "api.llm.internal.",
			qtype:    dnsmessage.TypeA,
			wantKind: actionForward,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lim := newLimiter()
			pending := newPendingRequests(lim, newFakeUDPConnPool())
			allow, useFake := egressPolicyCheck(t.Context(), tc.policy)
			h := newDNSHandler(pending, lim, allow, useFake, nil, nil)
			static := tc.static
			if static == nil {
				static = []string{"llm.internal", "mcp.internal"}
			}
			var err error
			if h.staticHosts, err = newStaticHosts(static); err != nil {
				t.Fatal(err)
			}
			q := dnsmessage.Question{
				Name:  dnsmessage.MustNewName(tc.qname),
				Type:  tc.qtype,
				Class: dnsmessage.ClassINET,
			}
			raw := buildTestMessage(t, dnsmessage.Header{ID: 0x2001, RecursionDesired: true}, []dnsmessage.Question{q})
			wantKind := tc.wantKind
			if wantKind == "" {
				wantKind = actionReply
			}

			for transport, act := range map[string]action{
				"UDP": h.onUDPRequest(raw, &net.UDPAddr{IP: net.ParseIP("169.254.17.2"), Port: 54321}, []string{"10.96.0.10:53"}),
				"TCP": h.onTCPRequest(raw),
			} {
				if act.kind != wantKind {
					t.Fatalf("%s action.kind = %v, want %v", transport, act.kind, wantKind)
				}
				if wantKind != actionReply {
					continue
				}
				var p dnsmessage.Parser
				hdr, err := p.Start(act.payload)
				if err != nil {
					t.Fatalf("parsing %s reply: %v", transport, err)
				}
				if hdr.ID != 0x2001 || !hdr.Response || hdr.RCode != tc.wantRCode {
					t.Errorf("%s reply header = %+v, want a response to query 0x2001 with %v", transport, hdr, tc.wantRCode)
				}
				if tc.wantAddress {
					checkStaticHostAddress(t, &p, q)
				} else {
					checkUncacheableNegativeAnswer(t, &p)
				}
				if got := lim.inFlight.occupied(); got != 0 {
					t.Errorf("inFlight slots = %d after %s reply, want 0", got, transport)
				}
			}
		})
	}
}

// The relay answers a static host itself, so the pod's resolvers, which do
// not know the name, are never asked.
func TestRelayAnswersStaticHostsWithoutUpstream(t *testing.T) {
	for _, tc := range []struct {
		network  string
		upstream func(t *testing.T) (string, func() int64)
		ask      func(*testing.T, net.Conn, []byte) []byte
	}{
		{
			network: "udp",
			upstream: func(t *testing.T) (string, func() int64) {
				var asked atomic.Int64
				address := newFakeResolver(t, func(query []byte) []byte {
					asked.Add(1)
					return dnsAnswer(query, byte(dnsmessage.RCodeNameError))
				})
				return address, asked.Load
			},
			ask: askUDP,
		},
		{
			network: "tcp",
			upstream: func(t *testing.T) (string, func() int64) {
				address, asked := newTCPResolver(t, func(query []byte) []byte {
					return dnsAnswer(query, byte(dnsmessage.RCodeNameError))
				})
				return address, asked.Load
			},
			ask: askTCP,
		},
	} {
		t.Run(tc.network, func(t *testing.T) {
			upstream, asked := tc.upstream(t)
			relay, err := NewRelayForUpstreams([]string{upstream})
			if err != nil {
				t.Fatal(err)
			}
			if err := relay.SetStaticHosts([]string{"LLM.internal.", "mcp.internal"}); err != nil {
				t.Fatal(err)
			}
			_, udpAddr, tcpAddr := serveLoopbackWithPolicy(t, relay, httpPolicy("llm.internal"))
			addr := udpAddr
			if tc.network == "tcp" {
				addr = tcpAddr
			}
			conn := dialRelay(t, tc.network, addr)

			query, q := dnsQueryForName(t, 1, "llm.internal.")
			answer := tc.ask(t, conn, query)
			var p dnsmessage.Parser
			hdr, err := p.Start(answer)
			if err != nil {
				t.Fatalf("parsing the relay's answer: %v", err)
			}
			if hdr.ID != 1 || !hdr.Response || hdr.RCode != dnsmessage.RCodeSuccess {
				t.Errorf("answer header = %+v, want a response to query 0x1 with %v", hdr, dnsmessage.RCodeSuccess)
			}
			checkStaticHostAddress(t, &p, q)

			unlistedQuery, unlistedQ := dnsQueryForName(t, 2, "mcp.internal.")
			checkAnswerForQuestion(t, tc.ask(t, conn, unlistedQuery), 2, unlistedQ, dnsmessage.RCodeNameError)

			if got := asked(); got != 0 {
				t.Errorf("the upstream resolver was asked %d queries, want 0", got)
			}
		})
	}
}

func TestNewStaticHostsRejectsInvalidNames(t *testing.T) {
	for _, name := range []string{"", ".", "*.internal", "a..b"} {
		if _, err := newStaticHosts([]string{name}); err == nil {
			t.Errorf("newStaticHosts(%q) succeeded, want an error", name)
		}
	}
}
