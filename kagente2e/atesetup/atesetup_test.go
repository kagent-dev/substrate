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

package atesetup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/localca"
	"go.ate.dev/substrate/internal/localjwtauthority"
)

// TestActorJWTAlgorithm covers the Kagent blocks for actorJWT.algorithm in
// cmd/ate-setup/internal/config (setting.go, load.go).
//
//	Scenario: a new actor JWT pool signs with ES384 unless told otherwise
//	  Given an empty namespace
//	  When ate-setup creates the JWT authority pool without --actor-jwt-algorithm
//	  Then every authority in the pool uses ES384
//
//	Scenario: ES384 is an accepted algorithm and an unknown one is refused
//	  Given an empty namespace
//	  When ate-setup creates the pool with --actor-jwt-algorithm ES384
//	  Then every authority in the pool uses ES384
//	  When it is run with an algorithm no version supports
//	  Then it fails naming ES384 among the accepted algorithms, and creates no pool
func TestActorJWTAlgorithm(t *testing.T) {
	for _, tc := range []struct {
		name, namespace string
		flags           []string
	}{
		{"default", "jwt-default", nil},
		{"ES384", "jwt-es384", []string{"--actor-jwt-algorithm", "ES384"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			createNamespace(t, tc.namespace)
			args := append([]string{"create", "jwt-authority-pool", "--kubeconfig", kubeconfig, "--namespace", tc.namespace}, tc.flags...)
			if out, err := runAteSetup(t, args...); err != nil {
				t.Fatalf("ate-setup %s: %v\n%s", strings.Join(args, " "), err, out)
			}
			// The namespace is the test's own, so every pool in it is new.
			pools := poolSecrets(t, tc.namespace)
			if len(pools) == 0 {
				t.Fatalf("ate-setup %s added no Secret with a pool", strings.Join(args, " "))
			}
			for name, data := range pools {
				pool, err := localjwtauthority.Unmarshal(data)
				if err != nil {
					t.Fatalf("%s: unmarshaling the JWT pool: %v", name, err)
				}
				if len(pool.Authorities) == 0 {
					t.Errorf("%s: JWT pool has no authorities", name)
				}
				for _, a := range pool.Authorities {
					if a.Algorithm != "ES384" {
						t.Errorf("%s: JWT pool authority %s uses %s, want ES384", name, a.ID, a.Algorithm)
					}
				}
			}
		})
	}

	t.Run("unknown", func(t *testing.T) {
		const namespace = "jwt-unknown"
		createNamespace(t, namespace)
		out, err := runAteSetup(t, "create", "jwt-authority-pool", "--kubeconfig", kubeconfig, "--namespace", namespace, "--actor-jwt-algorithm", "not-an-algorithm")
		if err == nil || !strings.Contains(out, "ES384") {
			t.Errorf("ate-setup with an unknown algorithm: error = %v, want a refusal naming ES384; output:\n%s", err, out)
		}
		if pools := poolSecrets(t, namespace); len(pools) != 0 {
			t.Errorf("ate-setup created %d pool Secrets after refusing the algorithm", len(pools))
		}
	})
}

// TestCAPoolsP384 covers the Kagent blocks in
// cmd/ate-setup/internal/steps/create.go.
//
//	Scenario: every CA pool ate-setup creates has a P-384 root
//	  Given empty namespaces
//	  When ate-setup creates the actor identity, egress MITM and pod
//	    certificate controller CA pools
//	  Then the root key of each of the five pools is ECDSA P-384
func TestCAPoolsP384(t *testing.T) {
	const namespace, podCertNamespace = "ca-pools", "podcertificate-controller-system"
	createNamespace(t, namespace)
	createNamespace(t, podCertNamespace)
	// Each command's pools are the Secrets it adds, so the test follows
	// whatever pools upstream names or adds.
	for _, sub := range []string{"actor-id-ca-pool", "egress-mitm-ca-pool", "podcertificate-controller-cas"} {
		before := poolSecrets(t, namespace, podCertNamespace)
		if out, err := runAteSetup(t, "create", sub, "--kubeconfig", kubeconfig, "--namespace", namespace); err != nil {
			t.Fatalf("ate-setup create %s: %v\n%s", sub, err, out)
		}
		added := 0
		for name, data := range poolSecrets(t, namespace, podCertNamespace) {
			if _, ok := before[name]; ok {
				continue
			}
			added++
			t.Run(sub+"/"+name, func(t *testing.T) {
				pool, err := localca.Unmarshal(data)
				if err != nil {
					t.Fatalf("unmarshaling the CA pool: %v", err)
				}
				if len(pool.CAs) == 0 {
					t.Fatal("CA pool is empty")
				}
				for _, ca := range pool.CAs {
					key, ok := ca.RootCertificate.PublicKey.(*ecdsa.PublicKey)
					if !ok {
						t.Errorf("CA %s root key is %T, want ECDSA P-384", ca.ID, ca.RootCertificate.PublicKey)
						continue
					}
					if key.Curve != elliptic.P384() {
						t.Errorf("CA %s root curve = %s, want P-384", ca.ID, key.Curve.Params().Name)
					}
				}
			})
		}
		if added == 0 {
			t.Errorf("ate-setup create %s added no Secret with a CA pool", sub)
		}
	}
}

// caPoolSecrets returns the "pool" data of every Secret in the namespaces,
// keyed by namespace/name.
func poolSecrets(t *testing.T, namespaces ...string) map[string][]byte {
	t.Helper()
	pools := map[string][]byte{}
	for _, ns := range namespaces {
		list, err := kube.CoreV1().Secrets(ns).List(t.Context(), metav1.ListOptions{})
		if err != nil {
			t.Fatalf("listing Secrets in %s: %v", ns, err)
		}
		for _, s := range list.Items {
			if data, ok := s.Data["pool"]; ok {
				pools[ns+"/"+s.Name] = data
			}
		}
	}
	return pools
}

// TestPublishReleaseImagesSourceURL covers the Kagent --source-url blocks in
// cmd/ate-setup/internal/cmd/publish.go and steps/publish.go.
//
//	Scenario: release images name the repository given by --source-url
//	  Given a docker on PATH that records its arguments and stops the build
//	  When ate-setup publish release-images runs with --source-url
//	  Then docker is asked to label the image with that source repository
//
//	Scenario: an empty source repository is refused
//	  When ate-setup publish release-images runs with an empty --source-url
//	  Then it fails naming --source-url before building anything
func TestPublishReleaseImagesSourceURL(t *testing.T) {
	const source = "https://example.invalid/fork/substrate"
	bin := t.TempDir()
	argsFile := filepath.Join(bin, "args")
	// Only a build is recorded and stopped; preflight calls such as
	// "buildx version" succeed.
	docker := `#!/usr/bin/env bash
for arg in "$@"; do
  if [ "$arg" = build ]; then
    printf '%s\n' "$@" >"${DOCKER_ARGS_FILE}"
    exit 17
  fi
done
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"DOCKER_ARGS_FILE=" + argsFile,
		"VERSION=v1.0.0",
	}
	publish := func(sourceURL string) (string, error) {
		return runAteSetupEnv(t, env, "publish", "release-images", "--ko-docker-repo", "example.invalid/substrate", "--overwrite", "--source-url="+sourceURL)
	}

	labeled := func(t *testing.T) {
		t.Helper()
		// The fake docker records its arguments and exits nonzero, so the
		// recorded arguments are the evidence it ran.
		out, err := publish(source)
		if err == nil {
			t.Fatalf("ate-setup publish release-images succeeded, want the fake docker to stop it; output:\n%s", out)
		}
		args, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatalf("reading docker's arguments, so ate-setup never asked docker to build: %v; output:\n%s", err, out)
		}
		want := "org.opencontainers.image.source=" + source
		lines := strings.Split(string(args), "\n")
		found := slices.Contains(lines, "--label="+want)
		for i := range lines[:max(len(lines)-1, 0)] {
			found = found || lines[i] == "--label" && lines[i+1] == want
		}
		if !found {
			t.Errorf("docker build arguments lack the label %s:\n%s", want, args)
		}
	}
	t.Run("labeled", labeled)

	t.Run("empty", func(t *testing.T) {
		// Anchor on a build that is labeled, so this binary knows the flag
		// even under a focused -run; an unknown flag also names --source-url.
		labeled(t)
		if t.Failed() {
			t.FailNow()
		}
		if err := os.Remove(argsFile); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out, err := publish("")
		if err == nil || !strings.Contains(out, "--source-url") {
			t.Errorf("ate-setup publish release-images with no source: error = %v, want one naming --source-url; output:\n%s", err, out)
		}
		if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
			t.Errorf("docker was asked to build with an empty --source-url")
		}
	})
}
