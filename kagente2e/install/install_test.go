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

// Package install checks the fork's install surface on a live cluster: the
// kubectl ate commands and the defaults the Kagent blocks set.
package install

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/internal/localca"
	"go.ate.dev/substrate/internal/localjwtauthority"
	"go.ate.dev/substrate/kagente2e/internal/testenv"
)

// TestKubectlAteStatus covers kubectl ate status (pkg/kagent/install).
//
//	Scenario: a healthy install reports every part ready
//	  Given a cluster installed with kubectl ate install
//	  When kubectl ate status runs
//	  Then the substrate-crds, substrate-podcert, substrate-atelet and substrate
//	    releases are deployed, every workload is fully ready, and every
//	    bootstrap Secret is present
func TestKubectlAteStatus(t *testing.T) {
	bin := buildKubectlAte(t)
	var last string
	err := testenv.WaitFor(t.Context(), 2*time.Minute, 5*time.Second, func() (bool, error) {
		out, err := run(t, bin, "status")
		last = out
		if err != nil {
			return false, err
		}
		return len(statusProblems(out)) == 0, nil
	})
	if err != nil {
		t.Fatalf("kubectl ate status did not report a healthy install: %v\nproblems: %s\noutput:\n%s",
			err, strings.Join(statusProblems(last), "; "), last)
	}
}

// statusProblems lists what in kubectl ate status output is not healthy.
func statusProblems(out string) []string {
	var problems []string
	releases := map[string]bool{}
	section := ""
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "RELEASE", "WORKLOAD", "SECRET":
			section = fields[0]
			continue
		}
		switch section {
		case "RELEASE":
			releases[fields[0]] = true
			if len(fields) != 7 || fields[5] != "deployed" {
				problems = append(problems, "release "+fields[0]+" is not deployed")
			}
		case "WORKLOAD":
			if len(fields) != 3 {
				problems = append(problems, "unparsed workload row "+line)
				continue
			}
			ready, desired, ok := strings.Cut(fields[2], "/")
			if !ok || ready != desired || desired == "0" {
				problems = append(problems, "workload "+fields[0]+" is "+fields[2])
			}
		case "SECRET":
			if len(fields) != 3 || fields[2] != "true" {
				problems = append(problems, "secret "+fields[0]+" is missing")
			}
		}
	}
	for _, want := range []string{"substrate-crds", "substrate-podcert", "substrate-atelet", "substrate"} {
		if !releases[want] {
			problems = append(problems, "release "+want+" is not listed")
		}
	}
	return problems
}

// TestAdminPoolDefaults covers the Kagent defaults of kubectl ate admin
// (cmd/kubectl-ate admin.go).
//
//	Scenario: make-ca-pool defaults to P-384
//	  Given no --key-type flag
//	  When kubectl ate admin make-ca-pool creates a pool Secret
//	  Then the pool's CA has a P-384 key
//
//	Scenario: make-jwt-pool and add-jwt-key default to ES384
//	  Given no --alg flag
//	  When kubectl ate admin make-jwt-pool creates a pool and add-jwt-key adds a key
//	  Then both authorities in the pool use ES384
func TestAdminPoolDefaults(t *testing.T) {
	ctx := t.Context()
	bin := buildKubectlAte(t)
	ns := e2e.CreateNamespace(t).Name
	secrets := e2e.GetClients().K8s.CoreV1().Secrets(ns)

	t.Run("make-ca-pool defaults to P-384", func(t *testing.T) {
		mustRun(t, bin, "admin", "make-ca-pool", "--secret-namespace", ns, "--name", "ca-pool", "--ca-id", "kagent-e2e")
		secret, err := secrets.Get(ctx, "ca-pool", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("reading the CA pool Secret: %v", err)
		}
		pool, err := localca.Unmarshal(secret.Data["pool"])
		if err != nil {
			t.Fatalf("decoding the CA pool: %v", err)
		}
		for _, ca := range pool.CAs {
			key, ok := ca.RootCertificate.PublicKey.(*ecdsa.PublicKey)
			if !ok || key.Curve != elliptic.P384() {
				t.Errorf("CA %s has a %T root key, want ECDSA P-384", ca.ID, ca.RootCertificate.PublicKey)
			}
		}
	})

	t.Run("make-jwt-pool and add-jwt-key default to ES384", func(t *testing.T) {
		mustRun(t, bin, "admin", "make-jwt-pool", "--secret-namespace", ns, "--name", "jwt-pool")
		mustRun(t, bin, "admin", "add-jwt-key", "--secret-namespace", ns, "--name", "jwt-pool")
		secret, err := secrets.Get(ctx, "jwt-pool", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("reading the JWT pool Secret: %v", err)
		}
		pool, err := localjwtauthority.Unmarshal(secret.Data["pool"])
		if err != nil {
			t.Fatalf("decoding the JWT pool: %v", err)
		}
		if len(pool.Authorities) != 2 {
			t.Fatalf("JWT pool has %d authorities, want 2", len(pool.Authorities))
		}
		for _, a := range pool.Authorities {
			if a.Algorithm != "ES384" {
				t.Errorf("authority %s uses %s, want ES384", a.ID, a.Algorithm)
			}
		}
	})
}

// TestActorWorkflowDeadlineDefault covers the Kagent --actor-workflow-deadline
// flag of ateapi (cmd/ateapi main.go).
//
//	Scenario: ateapi bounds actor workflows at five minutes by default
//	  Given the chart does not set --actor-workflow-deadline
//	  When ateapi starts
//	  Then it logs actor-workflow-deadline as 5m
func TestActorWorkflowDeadlineDefault(t *testing.T) {
	for pod, flags := range testenv.AteapiStartupFlags(t, t.Context(), "actor-workflow-deadline") {
		switch got := flags["actor-workflow-deadline"]; got {
		case "300000000000", "5m0s":
		case "":
			t.Errorf("%s did not log actor-workflow-deadline at startup", pod)
		default:
			t.Errorf("%s logged actor-workflow-deadline=%s, want 5m", pod, got)
		}
	}
}

// buildKubectlAte builds kubectl-ate from this checkout.
func buildKubectlAte(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "kubectl-ate")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/kubectl-ate")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building kubectl-ate: %v\n%s", err, out)
	}
	return bin
}

// run runs kubectl-ate against the cluster under test.
func run(t *testing.T, bin string, args ...string) (string, error) {
	t.Helper()
	if e2e.KubeConfig != "" {
		args = append(args, "--kubeconfig", e2e.KubeConfig)
	}
	if e2e.KubeContext != "" {
		args = append(args, "--context", e2e.KubeContext)
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func mustRun(t *testing.T, bin string, args ...string) {
	t.Helper()
	if out, err := run(t, bin, args...); err != nil {
		t.Fatalf("kubectl-ate %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
