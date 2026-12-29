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
