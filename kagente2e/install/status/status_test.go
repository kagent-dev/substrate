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

package status

import (
	"slices"
	"strings"
	"testing"
)

// healthy is kubectl ate status output from a helm-e2e install.
const healthy = `RELEASE            NAMESPACE                         CHART  APP    REVISION  STATUS    UPDATED
substrate-crds     ate-system                        0.1.0  0.1.0  1         deployed  2026-12-22T14:29:26Z
substrate-podcert  podcertificate-controller-system  0.1.0  0.1.0  1         deployed  2026-12-22T14:29:26Z
substrate-atelet   ate-system                        0.1.0  0.1.0  1         deployed  2026-12-22T14:29:38Z
substrate          ate-system                        0.1.0  0.1.0  1         deployed  2026-12-22T14:29:58Z

WORKLOAD                              NAMESPACE                         READY
deployment/podcertificate-controller  podcertificate-controller-system  1/1
deployment/ate-api-server             ate-system                        2/2
deployment/ate-controller             ate-system                        1/1
deployment/ate-idp-server             ate-system                        2/2
deployment/atenet-egress              ate-system                        1/1
deployment/atenet-router              ate-system                        1/1
deployment/k8s-credential-provider    ate-system                        1/1
deployment/rustfs                     ate-system                        1/1
daemonset/atelet                      ate-system                        1/1
statefulset/postgres                  ate-system                        1/1

SECRET                        NAMESPACE                         PRESENT
service-dns-ca-pool           podcertificate-controller-system  true
pod-identity-ca-pool          podcertificate-controller-system  true
postgres-ca-pool              podcertificate-controller-system  true
actor-id-jwt-pool             ate-system                        true
actor-id-ca-pool              ate-system                        true
actor-id-ca-certs             ate-system                        true
egress-mitm-ca-pool           ate-system                        true
rustfs-credentials            ate-system                        true
substrate-postgres-readwrite  ate-system                        true
substrate-postgres-owner      ate-system                        true
`

// TestProblems covers how install/TestKubectlAteStatus judges a healthy
// install.
//
//	Scenario: a healthy install
//	  Given status output listing every release, workload and Secret, all healthy
//	  When Problems judges it
//	  Then it reports nothing
//
//	Scenario: a row is missing
//	  Given that output with one release, workload or Secret row removed
//	  When Problems judges it
//	  Then it reports that name as not listed
//
//	Scenario: a row is unhealthy
//	  Given that output with one release failed, workload not ready, or Secret absent
//	  When Problems judges it
//	  Then it reports that name
func TestProblems(t *testing.T) {
	if got := Problems(healthy); len(got) != 0 {
		t.Fatalf("Problems(healthy) = %q, want none", got)
	}

	for _, name := range slices.Concat(Releases, Workloads, Secrets) {
		t.Run("missing "+name, func(t *testing.T) {
			got := Problems(withoutRow(t, name))
			if !slices.ContainsFunc(got, func(p string) bool { return strings.HasSuffix(p, " "+name+" is not listed") }) {
				t.Errorf("Problems without %s = %q, want it reported as not listed", name, got)
			}
		})
	}

	for _, tc := range []struct{ name, from, to, want string }{
		{"failed release", "1         deployed  2026-12-22T14:29:58Z", "1         failed    2026-12-22T14:29:58Z", "release substrate is not deployed"},
		{"workload not ready", "ate-system                        2/2\ndeployment/ate-controller", "ate-system                        1/2\ndeployment/ate-controller", "workload deployment/ate-api-server is 1/2"},
		{"secret absent", "substrate-postgres-owner      ate-system                        true", "substrate-postgres-owner      ate-system                        false", "secret substrate-postgres-owner is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(healthy, tc.from) {
				t.Fatalf("fixture lacks %q", tc.from)
			}
			got := Problems(strings.Replace(healthy, tc.from, tc.to, 1))
			if !slices.Contains(got, tc.want) {
				t.Errorf("Problems = %q, want %q", got, tc.want)
			}
		})
	}
}

// withoutRow is the healthy output without the row whose first field is name.
func withoutRow(t *testing.T, name string) string {
	t.Helper()
	var kept []string
	removed := false
	for line := range strings.SplitSeq(healthy, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == name {
			removed = true
			continue
		}
		kept = append(kept, line)
	}
	if !removed {
		t.Fatalf("fixture has no row for %s", name)
	}
	return strings.Join(kept, "\n")
}
