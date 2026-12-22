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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
//	  Then the pool's only authority uses ES384
//
//	Scenario: ES384 is an accepted algorithm and an unknown one is refused
//	  Given an empty namespace
//	  When ate-setup creates the pool with --actor-jwt-algorithm ES384
//	  Then the pool's only authority uses ES384
//	  When it is run with --actor-jwt-algorithm ES512
//	  Then it fails naming ES384, ES256 and RS256, and creates no pool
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
			pool, err := localjwtauthority.Unmarshal(secretData(t, tc.namespace, "actor-id-jwt-pool", "pool"))
			if err != nil {
				t.Fatalf("unmarshaling the JWT pool: %v", err)
			}
			if len(pool.Authorities) != 1 || pool.Authorities[0].Algorithm != "ES384" {
				var algs []string
				for _, a := range pool.Authorities {
					algs = append(algs, a.Algorithm)
				}
				t.Errorf("JWT pool authorities use %v, want one ES384 authority", algs)
			}
		})
	}

	t.Run("ES512", func(t *testing.T) {
		const namespace = "jwt-es512"
		createNamespace(t, namespace)
		out, err := runAteSetup(t, "create", "jwt-authority-pool", "--kubeconfig", kubeconfig, "--namespace", namespace, "--actor-jwt-algorithm", "ES512")
		if err == nil || !strings.Contains(out, "ES384, ES256 or RS256") {
			t.Errorf("ate-setup with ES512: error = %v, want a refusal naming ES384, ES256 or RS256; output:\n%s", err, out)
		}
		_, err = kube.CoreV1().Secrets(namespace).Get(t.Context(), "actor-id-jwt-pool", metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			t.Errorf("getting the JWT pool after a refused algorithm: error = %v, want NotFound", err)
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
	for _, sub := range []string{"actor-id-ca-pool", "egress-mitm-ca-pool", "podcertificate-controller-cas"} {
		if out, err := runAteSetup(t, "create", sub, "--kubeconfig", kubeconfig, "--namespace", namespace); err != nil {
			t.Fatalf("ate-setup create %s: %v\n%s", sub, err, out)
		}
	}
	for _, s := range []struct{ namespace, name string }{
		{namespace, "actor-id-ca-pool"},
		{namespace, "egress-mitm-ca-pool"},
		{podCertNamespace, "service-dns-ca-pool"},
		{podCertNamespace, "pod-identity-ca-pool"},
		{podCertNamespace, "postgres-ca-pool"},
	} {
		t.Run(s.name, func(t *testing.T) {
			pool, err := localca.Unmarshal(secretData(t, s.namespace, s.name, "pool"))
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
	docker := `#!/usr/bin/env bash
# ate-setup checks for the buildx plugin before it builds.
if [ "${1:-} ${2:-}" = "buildx version" ]; then
  exit 0
fi
printf '%s\n' "$@" >"${DOCKER_ARGS_FILE}"
# Stop before any build or registry access.
exit 17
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

	t.Run("labeled", func(t *testing.T) {
		out, err := publish(source)
		if err == nil || !strings.Contains(out, "exit status 17") {
			t.Fatalf("ate-setup publish release-images: error = %v, want the fake docker to stop it; output:\n%s", err, out)
		}
		args, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatalf("reading docker's arguments: %v", err)
		}
		if want := "--label=org.opencontainers.image.source=" + source; !slices.Contains(strings.Split(string(args), "\n"), want) {
			t.Errorf("docker build arguments lack %s:\n%s", want, args)
		}
	})

	t.Run("empty", func(t *testing.T) {
		if err := os.Remove(argsFile); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out, err := publish("")
		if err == nil || !strings.Contains(out, "--source-url") {
			t.Errorf("ate-setup publish release-images with no source: error = %v, want one naming --source-url; output:\n%s", err, out)
		}
		if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
			t.Errorf("docker ran with an empty --source-url")
		}
	})
}
