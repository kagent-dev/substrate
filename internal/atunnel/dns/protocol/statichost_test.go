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

package protocol

import (
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestNoDataPacket(t *testing.T) {
	q := dnsmessage.Question{
		Name:  dnsmessage.MustNewName("llm.internal."),
		Type:  dnsmessage.TypeAAAA,
		Class: dnsmessage.ClassINET,
	}
	reqHdr := dnsmessage.Header{ID: 0xabcd, RecursionDesired: true}
	pkt := NoDataPacket(reqHdr, q)

	var p dnsmessage.Parser
	gotHdr, err := p.Start(pkt)
	if err != nil {
		t.Fatalf("p.Start() unexpected error: %v", err)
	}
	if gotHdr.ID != reqHdr.ID || !gotHdr.Response || !gotHdr.RecursionDesired || !gotHdr.RecursionAvailable {
		t.Errorf("header = %+v, want ID %#x with QR, RD, and RA set", gotHdr, reqHdr.ID)
	}
	if gotHdr.RCode != dnsmessage.RCodeSuccess {
		t.Errorf("RCode = %v, want %v", gotHdr.RCode, dnsmessage.RCodeSuccess)
	}
	questions, err := p.AllQuestions()
	if err != nil {
		t.Fatalf("p.AllQuestions() unexpected error: %v", err)
	}
	if len(questions) != 1 || questions[0] != q {
		t.Errorf("questions = %+v, want [%+v]", questions, q)
	}
	answers, err := p.AllAnswers()
	if err != nil {
		t.Fatalf("p.AllAnswers() unexpected error: %v", err)
	}
	if len(answers) != 0 {
		t.Errorf("answers = %+v, want none", answers)
	}
	authorities, err := p.AllAuthorities()
	if err != nil {
		t.Fatalf("p.AllAuthorities() unexpected error: %v", err)
	}
	if len(authorities) != 1 {
		t.Fatalf("authorities = %+v, want one SOA record", authorities)
	}
	soa, ok := authorities[0].Body.(*dnsmessage.SOAResource)
	if !ok {
		t.Fatalf("authority record = %T, want *dnsmessage.SOAResource", authorities[0].Body)
	}
	if authorities[0].Header.TTL != 0 || soa.MinTTL != 0 {
		t.Errorf("SOA TTL = %d, MINIMUM = %d; want both 0", authorities[0].Header.TTL, soa.MinTTL)
	}
}

func TestAddressPacket(t *testing.T) {
	q := dnsmessage.Question{
		Name:  dnsmessage.MustNewName("LLM.internal."),
		Type:  dnsmessage.TypeA,
		Class: dnsmessage.ClassINET,
	}
	reqHdr := dnsmessage.Header{ID: 0xabcd, RecursionDesired: true}
	pkt := AddressPacket(reqHdr, q, [4]byte{192, 0, 0, 8}, 60)

	var p dnsmessage.Parser
	gotHdr, err := p.Start(pkt)
	if err != nil {
		t.Fatalf("p.Start() unexpected error: %v", err)
	}
	if gotHdr.ID != reqHdr.ID || !gotHdr.Response || !gotHdr.RecursionDesired || !gotHdr.RecursionAvailable {
		t.Errorf("header = %+v, want ID %#x with QR, RD, and RA set", gotHdr, reqHdr.ID)
	}
	if gotHdr.RCode != dnsmessage.RCodeSuccess {
		t.Errorf("RCode = %v, want %v", gotHdr.RCode, dnsmessage.RCodeSuccess)
	}
	questions, err := p.AllQuestions()
	if err != nil {
		t.Fatalf("p.AllQuestions() unexpected error: %v", err)
	}
	if len(questions) != 1 || questions[0] != q {
		t.Errorf("questions = %+v, want [%+v]", questions, q)
	}
	answers, err := p.AllAnswers()
	if err != nil {
		t.Fatalf("p.AllAnswers() unexpected error: %v", err)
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
	if h := answers[0].Header; h.Name != q.Name || h.Class != dnsmessage.ClassINET || h.TTL != 60 {
		t.Errorf("answer header = %+v, want the question's name, ClassINET, and TTL 60", h)
	}
}

func TestAddressPacketUnencodableQuestion(t *testing.T) {
	// A zero-value Name cannot be encoded; the reply is SERVFAIL, not an
	// answer for a name nobody asked about.
	badQ := dnsmessage.Question{Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	reqHdr := dnsmessage.Header{ID: 0x4321}
	pkt := AddressPacket(reqHdr, badQ, [4]byte{192, 0, 0, 8}, 60)

	var p dnsmessage.Parser
	gotHdr, err := p.Start(pkt)
	if err != nil {
		t.Fatalf("p.Start() unexpected error: %v", err)
	}
	if gotHdr.ID != reqHdr.ID || gotHdr.RCode != dnsmessage.RCodeServerFailure {
		t.Errorf("header = %+v, want ID %#x and SERVFAIL", gotHdr, reqHdr.ID)
	}
}
