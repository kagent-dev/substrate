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

package controllers

import (
	"slices"
	"testing"

	"go.ate.dev/substrate/internal/egresspolicy"
	"go.ate.dev/substrate/internal/installdefaults"
)

func TestBuildDeploymentApplyConfigAppendsWorkerExtraArgs(t *testing.T) {
	build := func(extraArgs ...string) []string {
		return buildDeploymentApplyConfig(testWorkerPoolApplyConfig(nil), workerOTelSettings{}, WorkerPprofSettings{}, installdefaults.SystemNamespace, installdefaults.AteletServiceAccount, installdefaults.RouterServiceAccount, egresspolicy.DNSEgressPolicyEnforceInAtunnel, nil, extraArgs...).
			Spec.Template.Spec.Containers[0].Args
	}

	base := build()
	extra := []string{"--dns-static-hosts=llm.internal,mcp.internal", "--preview=a"}
	got := build(extra...)
	// Appended last and unchanged, so a repeated flag such as --preview
	// overrides the controller's own value.
	if want := append(slices.Clone(base), extra...); !slices.Equal(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}
