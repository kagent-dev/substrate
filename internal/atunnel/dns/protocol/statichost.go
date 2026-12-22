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

import "golang.org/x/net/dns/dnsmessage"

// rcodeMask covers the RCODE, the low four bits of a DNS header's fourth byte
// (RFC 1035 section 4.1.1).
const rcodeMask = 0x0f

// NoDataPacket returns a serialized NOERROR response to the question q with
// no answer: the name exists and has no record of the type asked for. It is
// NXDomainPacket's response with the RCODE cleared, so it carries the same SOA
// record that keeps resolvers from caching it.
func NoDataPacket(hdr dnsmessage.Header, q dnsmessage.Question) []byte {
	pkt := NXDomainPacket(hdr, q)
	pkt[3] &^= rcodeMask
	return pkt
}

// AddressPacket returns a serialized response to the question q whose answer
// is one A record holding addr, cacheable for ttl seconds. If the response
// cannot be built, it returns a SERVFAIL response.
func AddressPacket(hdr dnsmessage.Header, q dnsmessage.Question, addr [4]byte, ttl uint32) []byte {
	b := dnsmessage.NewBuilder(nil, responseHeader(hdr, dnsmessage.RCodeSuccess))
	if err := b.StartQuestions(); err != nil {
		return ErrorPacket(hdr, dnsmessage.RCodeServerFailure, &q)
	}
	if err := b.Question(q); err != nil {
		return ErrorPacket(hdr, dnsmessage.RCodeServerFailure, &q)
	}
	if err := b.StartAnswers(); err != nil {
		return ErrorPacket(hdr, dnsmessage.RCodeServerFailure, &q)
	}
	if err := b.AResource(
		dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: ttl},
		dnsmessage.AResource{A: addr},
	); err != nil {
		return ErrorPacket(hdr, dnsmessage.RCodeServerFailure, &q)
	}
	out, err := b.Finish()
	if err != nil {
		return ErrorPacket(hdr, dnsmessage.RCodeServerFailure, &q)
	}
	return out
}
