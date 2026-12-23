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

// Package workers checks that an actor gives its worker back when it stops
// running, so a waiting actor can take it.
package workers

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/kagente2e/forktest"
)

var manifests = e2e.SubstrateFixtureManifests{
	Pool:     "kagente2e/fixtures/workers/pool.yaml.tmpl",
	Template: "kagente2e/fixtures/workers/template.yaml.tmpl",
}

// releaseWait bounds how long a freed worker may take to accept the next
// actor. It is well under ResumeActorAwaitCapacity's budget, so a worker that
// is only freed by some later sweep fails here.
const releaseWait = 30 * time.Second

// TestWorkerRelease checks the outcome of the worker release that the Kagent
// UpdateActorAndRelease blocks pass through (workflow_suspend.go,
// workflow_delete.go). It passes without those blocks: upstream also releases
// the worker in the actor's write and applies it to the cache at commit. It
// fails if a sync breaks the release, for example in a conflicted merge of
// those callers.
//
//	Scenario: suspending an actor frees its worker
//	  Given a pool with one worker that fits one actor, and actor A RUNNING on it
//	  And resuming actor B returns ResourceExhausted
//	  When A is suspended
//	  Then resuming B succeeds within 30s and B runs on the worker A had
//
//	Scenario: deleting a running actor frees its worker
//	  Given the same pool with actor A RUNNING and B refused for capacity
//	  When A is deleted while running
//	  Then resuming B succeeds within 30s and B runs on the worker A had
func TestWorkerRelease(t *testing.T) {
	ctx := t.Context()
	clients := e2e.GetClients()
	atespace, templates := e2e.DeploySubstrateFixture(t, ctx, clients, manifests, "kagent-workers", nil)
	template := templates[0].GetMetadata().GetName()

	for _, tc := range []struct {
		name, prefix string
		stop         func(t *testing.T, ref *ateapi.ObjectRef)
	}{
		{"suspending an actor frees its worker", "suspend", func(t *testing.T, ref *ateapi.ObjectRef) {
			if _, err := clients.SubstrateAPI.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: ref}); err != nil {
				t.Fatalf("SuspendActor %s: %v", ref.GetName(), err)
			}
		}},
		{"deleting a running actor frees its worker", "delete", func(t *testing.T, ref *ateapi.ObjectRef) {
			if _, err := clients.SubstrateAPI.DeleteActor(ctx, &ateapi.DeleteActorRequest{Actor: ref}); err != nil {
				t.Fatalf("DeleteActor %s: %v", ref.GetName(), err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := forktest.CreateActor(t, ctx, atespace, tc.prefix+"-first", template)
			second := forktest.CreateActor(t, ctx, atespace, tc.prefix+"-second", template)

			if _, err := e2e.ResumeActorAwaitCapacity(t, ctx, clients, &ateapi.ResumeActorRequest{Actor: first}); err != nil {
				t.Fatalf("ResumeActor %s: %v", first.GetName(), err)
			}
			worker := workerPod(t, ctx, first)

			// Precondition: the pool is full, so B's resume depends on A's release.
			_, err := clients.SubstrateAPI.ResumeActor(ctx, &ateapi.ResumeActorRequest{Actor: second})
			if status.Code(err) != codes.ResourceExhausted {
				t.Fatalf("precondition: ResumeActor %s with the only worker busy returned %v, want ResourceExhausted", second.GetName(), err)
			}

			tc.stop(t, first)

			start := time.Now()
			// Every attempt shares the release deadline, so a resume that only
			// succeeds after it can't count.
			releaseCtx, cancel := context.WithTimeout(ctx, releaseWait)
			defer cancel()
			if err := forktest.WaitFor(releaseCtx, releaseWait, time.Second, func() (bool, error) {
				_, err := clients.SubstrateAPI.ResumeActor(releaseCtx, &ateapi.ResumeActorRequest{Actor: second})
				switch status.Code(err) {
				case codes.OK:
					return true, nil
				case codes.ResourceExhausted, codes.Aborted, codes.DeadlineExceeded, codes.Canceled:
					return false, err
				default:
					t.Fatalf("ResumeActor %s: %v", second.GetName(), err)
					return false, err
				}
			}); err != nil {
				t.Fatalf("worker %s was not released for %s within %v: %v", worker, second.GetName(), releaseWait, err)
			}
			elapsed := time.Since(start)
			if elapsed > releaseWait {
				t.Fatalf("%s resumed %v after %s stopped, want within %v", second.GetName(), elapsed.Round(time.Millisecond), first.GetName(), releaseWait)
			}
			t.Logf("%s resumed %v after %s stopped", second.GetName(), elapsed.Round(time.Millisecond), first.GetName())
			if got := workerPod(t, ctx, second); got != worker {
				t.Errorf("%s runs on %s, want the released worker %s", second.GetName(), got, worker)
			}
		})
	}
}

// workerPod is the pod a RUNNING actor was placed on.
func workerPod(t *testing.T, ctx context.Context, ref *ateapi.ObjectRef) string {
	t.Helper()
	actor, err := e2e.GetClients().SubstrateAPI.GetActor(ctx, &ateapi.GetActorRequest{Actor: ref})
	if err != nil {
		t.Fatalf("GetActor %s: %v", ref.GetName(), err)
	}
	if got := actor.GetStatus().GetState(); got != ateapi.ActorState_ACTOR_STATE_RUNNING {
		t.Fatalf("actor %s is %v, want RUNNING", ref.GetName(), got)
	}
	pod := actor.GetStatus().GetWorkerAssignment().GetWorkerPod()
	if pod == "" {
		t.Fatalf("actor %s is RUNNING with no worker pod", ref.GetName())
	}
	return pod
}
