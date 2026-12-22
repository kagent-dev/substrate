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
	"regexp"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/internal/localca"
	"go.ate.dev/substrate/internal/localjwtauthority"
	"go.ate.dev/substrate/kagente2e/forktest"
	"go.ate.dev/substrate/kagente2e/install/status"
)

// TestKubectlAteStatus covers kubectl ate status (pkg/kagent/install).
//
//	Scenario: a healthy install reports every part ready
//	  Given a cluster installed with kubectl ate install
//	  When kubectl ate status runs
//	  Then it lists every release, workload and bootstrap Secret in
//	    install/status, each release deployed, each workload fully ready and
//	    each Secret present
func TestKubectlAteStatus(t *testing.T) {
	bin := buildKubectlAte(t)
	var last string
	err := forktest.WaitFor(t.Context(), 2*time.Minute, 5*time.Second, func() (bool, error) {
		out, err := run(t, bin, "status")
		last = out
		if err != nil {
			return false, err
		}
		return len(status.Problems(out)) == 0, nil
	})
	if err != nil {
		t.Fatalf("kubectl ate status did not report a healthy install: %v\nproblems: %s\noutput:\n%s",
			err, strings.Join(status.Problems(last), "; "), last)
	}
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
//	  And each command's help shows --alg defaulting to ES384
//
// The two commands share the variable --alg sets, so the last registration's
// default reaches both; only the help shows each command's own default.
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
		if len(pool.CAs) != 1 || pool.CAs[0].ID != "kagent-e2e" {
			t.Fatalf("CA pool has %d CAs, want only kagent-e2e", len(pool.CAs))
		}
		for _, ca := range pool.CAs {
			key, ok := ca.RootCertificate.PublicKey.(*ecdsa.PublicKey)
			if !ok || key.Curve != elliptic.P384() {
				t.Errorf("CA %s has a %T root key, want ECDSA P-384", ca.ID, ca.RootCertificate.PublicKey)
			}
		}
	})

	t.Run("make-jwt-pool and add-jwt-key default to ES384", func(t *testing.T) {
		readPool := func() map[string]string {
			t.Helper()
			secret, err := secrets.Get(ctx, "jwt-pool", metav1.GetOptions{})
			if err != nil {
				t.Fatalf("reading the JWT pool Secret: %v", err)
			}
			pool, err := localjwtauthority.Unmarshal(secret.Data["pool"])
			if err != nil {
				t.Fatalf("decoding the JWT pool: %v", err)
			}
			algs := map[string]string{}
			for _, a := range pool.Authorities {
				algs[a.ID] = a.Algorithm
			}
			return algs
		}
		mustRun(t, bin, "admin", "make-jwt-pool", "--secret-namespace", ns, "--name", "jwt-pool")
		made := readPool()
		if len(made) == 0 {
			t.Fatal("make-jwt-pool created no authority")
		}
		for id, alg := range made {
			if alg != "ES384" {
				t.Errorf("make-jwt-pool authority %s uses %s, want ES384", id, alg)
			}
		}
		mustRun(t, bin, "admin", "add-jwt-key", "--secret-namespace", ns, "--name", "jwt-pool")
		added := 0
		for id, alg := range readPool() {
			if _, ok := made[id]; ok {
				continue
			}
			added++
			if alg != "ES384" {
				t.Errorf("add-jwt-key authority %s uses %s, want ES384", id, alg)
			}
		}
		if added == 0 {
			t.Error("add-jwt-key added no authority")
		}
		for _, cmd := range []string{"make-jwt-pool", "add-jwt-key"} {
			out, err := run(t, bin, "admin", cmd, "--help")
			if err != nil {
				t.Fatalf("kubectl-ate admin %s --help: %v\n%s", cmd, err, out)
			}
			if !regexp.MustCompile(`--alg string .*\(default "ES384"\)`).MatchString(out) {
				t.Errorf("kubectl-ate admin %s --help doesn't show --alg defaulting to ES384:\n%s", cmd, out)
			}
		}
	})
}

// TestActorWorkflowDeadlineDefault covers the Kagent --actor-workflow-deadline
// flag of ateapi (cmd/ateapi main.go). It reads only the flag's logged value;
// faults/TestWorkflowDeadlineEndsHungResume checks that the deadline reaches
// the workflows.
//
//	Scenario: ateapi's workflow deadline flag defaults to five minutes
//	  Given the chart does not set --actor-workflow-deadline
//	  When ateapi starts
//	  Then it logs actor-workflow-deadline as 5m
func TestActorWorkflowDeadlineDefault(t *testing.T) {
	for pod, flags := range forktest.AteapiStartupFlags(t, t.Context(), "actor-workflow-deadline") {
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
