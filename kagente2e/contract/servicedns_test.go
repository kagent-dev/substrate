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

package contract

import (
	"testing"

	"go.ate.dev/substrate/internal/e2e"
)

// TestServiceDNSTLSKeyP384 covers the Kagent keyType block in
// internal/e2e/serverpod.go.
//
//	Scenario: E2E test servers request a P-384 service-DNS certificate
//	  Given a ServerPod spec
//	  When e2e.ServiceDNSTLS adds its service-DNS certificate volume
//	  Then the podCertificate projection sets keyType ECDSAP384
func TestServiceDNSTLSKeyP384(t *testing.T) {
	spec := e2e.ServiceDNSTLS(e2e.ServerPod{})
	found := 0
	for _, v := range spec.Volumes {
		if v.Projected == nil {
			continue
		}
		for _, src := range v.Projected.Sources {
			pc := src.PodCertificate
			if pc == nil {
				continue
			}
			found++
			if pc.KeyType != "ECDSAP384" {
				t.Errorf("podCertificate for signer %s has keyType %q, want ECDSAP384", pc.SignerName, pc.KeyType)
			}
		}
	}
	if found == 0 {
		t.Fatal("ServiceDNSTLS added no podCertificate projection")
	}
}
