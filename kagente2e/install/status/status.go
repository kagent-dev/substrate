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

// Package status judges the output of kubectl ate status against the install
// that helm-e2e makes.
package status

import (
	"strings"
)

// Releases, Workloads and Secrets are what kubectl ate status must list for
// the helm-e2e install.
var (
	Releases = []string{"substrate-crds", "substrate-podcert", "substrate-atelet", "substrate"}

	Workloads = []string{
		"deployment/podcertificate-controller",
		"deployment/ate-api-server",
		"deployment/ate-controller",
		"deployment/ate-idp-server",
		"deployment/atenet-egress",
		"deployment/atenet-router",
		"deployment/k8s-credential-provider",
		"deployment/rustfs",
		"daemonset/atelet",
		"statefulset/postgres",
	}

	Secrets = []string{
		"service-dns-ca-pool",
		"pod-identity-ca-pool",
		"postgres-ca-pool",
		"actor-id-jwt-pool",
		"actor-id-ca-pool",
		"actor-id-ca-certs",
		"egress-mitm-ca-pool",
		"rustfs-credentials",
		"substrate-postgres-readwrite",
		"substrate-postgres-owner",
	}
)

// Problems lists what in kubectl ate status output is unhealthy or missing.
// An empty result means every expected release is deployed, every expected
// workload is fully ready, and every expected Secret is present.
func Problems(out string) []string {
	var problems []string
	seen := map[string]map[string]bool{"RELEASE": {}, "WORKLOAD": {}, "SECRET": {}}
	section := ""
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if _, ok := seen[fields[0]]; ok {
			section = fields[0]
			continue
		}
		switch section {
		case "RELEASE":
			seen[section][fields[0]] = true
			if len(fields) != 7 || fields[5] != "deployed" {
				problems = append(problems, "release "+fields[0]+" is not deployed")
			}
		case "WORKLOAD":
			seen[section][fields[0]] = true
			if len(fields) != 3 {
				problems = append(problems, "unparsed workload row "+line)
				continue
			}
			ready, desired, ok := strings.Cut(fields[2], "/")
			if !ok || ready != desired || desired == "0" {
				problems = append(problems, "workload "+fields[0]+" is "+fields[2])
			}
		case "SECRET":
			seen[section][fields[0]] = true
			if len(fields) != 3 || fields[2] != "true" {
				problems = append(problems, "secret "+fields[0]+" is missing")
			}
		}
	}
	for _, want := range []struct {
		section, kind string
		names         []string
	}{
		{"RELEASE", "release", Releases},
		{"WORKLOAD", "workload", Workloads},
		{"SECRET", "secret", Secrets},
	} {
		for _, name := range want.names {
			if !seen[want.section][name] {
				problems = append(problems, want.kind+" "+name+" is not listed")
			}
		}
	}
	return problems
}
