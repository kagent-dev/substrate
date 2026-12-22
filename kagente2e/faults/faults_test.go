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

// Package faults injects faults into a running install and checks that the
// Kagent blocks that bound or recover from them still work. It needs a kind
// cluster installed with a short ateapi --actor-workflow-deadline, so it only
// runs when E2E_FAULTS=1 (.github/workflows/kagent-faults-e2e.yaml).
package faults

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/kagente2e/forktest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxDeadline keeps the deadline well under the time kubelet takes to restart
// a paused atelet (see forktest.PauseAtelet). A restart closes the connection
// ateapi is waiting on, which would end the resume with or without the
// deadline.
const maxDeadline = 15 * time.Second

// slack allows for the work a resume does before it reaches atelet.
const slack = 5 * time.Second

// TestWorkflowDeadlineEndsHungResume covers the Kagent block in
// acquireActorLease (cmd/ateapi/internal/controlapi/workflow.go) that bounds
// each actor workflow by --actor-workflow-deadline.
//
//	Scenario: a resume against a hung atelet ends at the workflow deadline
//	  Given an install whose ateapi logs an --actor-workflow-deadline up to 15s
//	  And an actor that resumes and suspends
//	  When atelet stops answering and the actor is resumed
//	  Then the resume fails within the deadline and a few seconds
//	  When atelet answers again
//	  Then the actor resumes
func TestWorkflowDeadlineEndsHungResume(t *testing.T) {
	if os.Getenv("E2E_FAULTS") != "1" {
		t.Skip("needs a kind install with a short ateapi --actor-workflow-deadline; set E2E_FAULTS=1")
	}
	ctx := t.Context()
	var deadline time.Duration
	for pod, flags := range forktest.RequiredAteapiStartupFlags(t, ctx, "actor-workflow-deadline") {
		d, err := loggedDuration(flags["actor-workflow-deadline"])
		if err != nil || d <= 0 || d > maxDeadline {
			t.Fatalf("precondition: %s logged actor-workflow-deadline=%q, want a duration up to %v", pod, flags["actor-workflow-deadline"], maxDeadline)
		}
		deadline = max(deadline, d)
	}

	clients := e2e.GetClients()
	atespace, template := e2e.DeployProbe(t, "faults", e2e.WithoutGoldenSnapshot())
	ref := forktest.CreateActor(t, ctx, atespace, "hung-resume", template.GetMetadata().GetName())
	req := &ateapi.ResumeActorRequest{Actor: ref}
	if _, err := e2e.ResumeActorAwaitCapacity(t, ctx, clients, req); err != nil {
		t.Fatalf("precondition: resuming the actor: %v", err)
	}
	if _, err := clients.SubstrateAPI.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: ref}); err != nil {
		t.Fatalf("precondition: suspending the actor: %v", err)
	}

	resumeAtelet := forktest.PauseAtelet(t, ctx)
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	start := time.Now()
	_, err := clients.SubstrateAPI.ResumeActor(callCtx, req)
	elapsed := time.Since(start)
	resumeAtelet()
	if err == nil {
		t.Fatal("resume succeeded while atelet was paused; the fault was not injected")
	}
	// The deadline starts after the RPC does, so an earlier failure has some
	// other cause.
	if code := status.Code(err); code != codes.DeadlineExceeded || elapsed < deadline {
		t.Fatalf("resume against a paused atelet ended after %v with %v; want DeadlineExceeded no sooner than the %v workflow deadline",
			elapsed.Round(time.Millisecond), err, deadline)
	}
	if limit := deadline + slack; elapsed > limit {
		t.Fatalf("resume against a paused atelet ended after %v with %v; the %v workflow deadline should have ended it within %v. "+
			"Check the Kagent block in acquireActorLease (cmd/ateapi/internal/controlapi/workflow.go).", elapsed.Round(time.Second), err, deadline, limit)
	}
	t.Logf("resume against a paused atelet ended after %v: %v", elapsed.Round(time.Second), err)

	recoverCtx, cancelRecover := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelRecover()
	err = forktest.WaitFor(recoverCtx, 2*time.Minute, 3*time.Second, func() (bool, error) {
		_, err := clients.SubstrateAPI.ResumeActor(recoverCtx, req)
		return err == nil, err
	})
	if err != nil {
		t.Fatalf("resuming the actor after atelet answered again: %v", err)
	}
}

// loggedDuration reads a duration from the startup flag log, which records it
// in nanoseconds.
func loggedDuration(v string) (time.Duration, error) {
	if ns, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Duration(ns), nil
	}
	return time.ParseDuration(v)
}
