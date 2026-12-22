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

// Package insecure runs the actor lifecycle on an install whose ateapi and
// atelet talk without transport security. It needs a cluster installed with
// ateapi --atelet-insecure and atelet --grpc-insecure, so it only runs when
// E2E_ATELET_INSECURE=1 (.github/workflows/kagent-insecure-e2e.yaml).
package insecure

import (
	"os"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/kagente2e/forktest"
)

// TestInsecureAteletLifecycle covers the Kagent blocks that let ateapi dial
// atelet without TLS (cmd/ateapi main.go) and let atelet serve without it
// (cmd/atelet main.go).
//
//	Scenario: the lane really is insecure
//	  Given an install made with --atelet-insecure and --grpc-insecure
//	  When ateapi starts
//	  Then every ateapi pod logs atelet-insecure=true
//
//	Scenario: an actor resumes, suspends and resumes again
//	  Given that install and a probe template
//	  When an actor is resumed, suspended, and resumed
//	  Then each call succeeds and the actor ends RUNNING
func TestInsecureAteletLifecycle(t *testing.T) {
	if os.Getenv("E2E_ATELET_INSECURE") != "1" {
		t.Skip("needs an install with ateapi --atelet-insecure and atelet --grpc-insecure; set E2E_ATELET_INSECURE=1")
	}
	ctx := t.Context()
	for pod, flags := range forktest.RequiredAteapiStartupFlags(t, ctx, "atelet-insecure") {
		if got := flags["atelet-insecure"]; got != "true" {
			t.Fatalf("precondition: %s logged atelet-insecure=%q, want true", pod, got)
		}
	}

	clients := e2e.GetClients()
	atespace, template := e2e.DeployProbe(t, "insecure", e2e.WithoutGoldenSnapshot())
	ref := forktest.CreateActor(t, ctx, atespace, "lifecycle", template.GetMetadata().GetName())
	for i, step := range []string{"resume", "suspend", "resume"} {
		var err error
		if step == "resume" {
			_, err = e2e.ResumeActorAwaitCapacity(t, ctx, clients, &ateapi.ResumeActorRequest{Actor: ref})
		} else {
			_, err = clients.SubstrateAPI.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: ref})
		}
		if status.Code(err) == codes.ResourceExhausted {
			t.Fatalf("step %d (%s): %v\n"+
				"No worker became schedulable. A worker needs an epoch and its sandbox class, which it reports through "+
				"atelet's worker support broker, and the Kagent --grpc-insecure block in cmd/atelet/main.go does not start "+
				"that broker. See the known defect in kagente2e/README.md.", i+1, step, err)
		}
		if err != nil {
			t.Fatalf("step %d (%s): %v", i+1, step, err)
		}
	}
	actor, err := clients.SubstrateAPI.GetActor(ctx, &ateapi.GetActorRequest{Actor: ref})
	if err != nil {
		t.Fatalf("GetActor: %v", err)
	}
	if got := actor.GetStatus().GetState(); got != ateapi.ActorState_ACTOR_STATE_RUNNING {
		t.Errorf("actor is %v after resume, suspend, resume; want RUNNING", got)
	}
}
