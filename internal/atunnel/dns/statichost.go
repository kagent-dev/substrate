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
	"fmt"
	"net/netip"
	"strings"

	"go.ate.dev/substrate/internal/atunnel/dns/protocol"
	"golang.org/x/net/dns/dnsmessage"
)

// staticHostAddress is the address the relay answers for a static host. It is
// the IPv4 dummy address (RFC 7600), which no host has. The actor's TCP to it
// is redirected to atunnel like TCP to any other address outside the actor
// subnet, and the egress gateway decides on the request's Host header.
var staticHostAddress = netip.AddrFrom4([4]byte{192, 0, 0, 8})

// staticHostTTL is the TTL in seconds of a static host's A record. The
// address is fixed, so a cached answer is never wrong.
const staticHostTTL = 60

// staticHosts is the set of names the relay answers itself, as canonical
// question names: lower case, with the trailing dot. These are names the
// egress gateway serves and no resolver knows. The relay does not know what
// they are for; the install configures them.
type staticHosts map[string]struct{}

// newStaticHosts returns the set for names, each a hostname such as
// "llm.internal", with or without a trailing dot.
func newStaticHosts(names []string) (staticHosts, error) {
	hosts := make(staticHosts, len(names))
	for _, name := range names {
		fqdn := strings.ToLower(strings.TrimSuffix(name, ".")) + "."
		// A name with an empty label or a wildcard can never equal a question's.
		if _, err := dnsmessage.NewName(fqdn); err != nil || strings.HasPrefix(fqdn, ".") || strings.Contains(fqdn, "..") || strings.Contains(fqdn, "*") {
			return nil, fmt.Errorf("dns: invalid static host %q", name)
		}
		hosts[fqdn] = struct{}{}
	}
	return hosts, nil
}

// has reports whether the canonicalized question q asks about a static host.
func (s staticHosts) has(q dnsmessage.Question) bool {
	_, ok := s[q.Name.String()]
	return ok
}

// staticHostReply returns the relay's answer to the question q about a static
// host: staticHostAddress for an A question, and no record for any other
// type, so that a client that asks for AAAA uses the A record.
func staticHostReply(hdr dnsmessage.Header, q dnsmessage.Question) []byte {
	if q.Type == dnsmessage.TypeA && q.Class == dnsmessage.ClassINET {
		return protocol.AddressPacket(hdr, q, staticHostAddress, staticHostTTL)
	}
	return protocol.NoDataPacket(hdr, q)
}

// SetStaticHosts makes the relay answer an A question for each of names with
// a fixed dummy address instead of asking a resolver, when the actor's egress
// policy allows the name. It is for names the egress gateway serves itself.
// Call it before the relay serves.
func (r *Relay) SetStaticHosts(names []string) error {
	hosts, err := newStaticHosts(names)
	if err != nil {
		return err
	}
	r.staticHosts = hosts
	return nil
}
