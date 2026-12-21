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

// Package testenv runs the kagente2e suites on the shared e2e harness.
package testenv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/e2e"
)

// Main runs an e2e suite from the substrate repository root.
//
// The harness resolves fixture manifests and ko builds against the nearest
// go.mod above the working directory, which inside this module is
// kagente2e/go.mod. Moving to the parent module first makes repository-relative
// paths such as internal/e2e/fixtures resolve as they do for the upstream suites.
func Main(m *testing.M) {
	root, err := RepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.Chdir(root); err != nil {
		fmt.Fprintf(os.Stderr, "chdir %s: %v\n", root, err)
		os.Exit(1)
	}
	os.Exit(e2e.RunTestMain(m))
}

// RepoRoot returns the substrate repository root: the closest directory above
// the working directory that holds both go.mod and kagente2e/go.mod.
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if isFile(filepath.Join(dir, "go.mod")) && isFile(filepath.Join(dir, "kagente2e", "go.mod")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("substrate repository root not found above the working directory")
		}
		dir = parent
	}
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// AteapiStartupFlags returns the flag values every ateapi pod logged at
// startup, keyed by pod name. ateapi logs one "Starting" record with each flag
// as a key=value attribute; a value is the raw text after "key=".
func AteapiStartupFlags(t *testing.T, ctx context.Context, keys ...string) map[string]map[string]string {
	t.Helper()
	clients := e2e.GetClients()
	ns := e2e.SystemNamespace()
	pods, err := clients.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("listing pods in %s: %v", ns, err)
	}
	deployment := e2e.ResourceName("ate-api-server")
	out := map[string]map[string]string{}
	for _, pod := range pods.Items {
		if !strings.HasPrefix(pod.Name, deployment+"-") || pod.Status.Phase != corev1.PodRunning {
			continue
		}
		container := ateapiContainer(&pod)
		raw, err := clients.K8s.CoreV1().Pods(ns).GetLogs(pod.Name, &corev1.PodLogOptions{Container: container}).Do(ctx).Raw()
		if err != nil {
			t.Fatalf("reading logs of %s/%s: %v", ns, pod.Name, err)
		}
		values := map[string]string{}
		for line := range strings.SplitSeq(string(raw), "\n") {
			for _, key := range keys {
				if _, seen := values[key]; seen {
					continue
				}
				if v, ok := attr(line, key); ok {
					values[key] = v
				}
			}
		}
		out[pod.Name] = values
	}
	if len(out) == 0 {
		t.Fatalf("no running %s pods in %s", deployment, ns)
	}
	return out
}

// ateapiContainer picks the ateapi container, which the chart names after
// the deployment's component and lists first, ahead of any sidecar.
func ateapiContainer(pod *corev1.Pod) string {
	for _, c := range pod.Spec.Containers {
		if strings.Contains(c.Name, "api") {
			return c.Name
		}
	}
	return pod.Spec.Containers[0].Name
}

// attr extracts key's value from a text or JSON slog line.
func attr(line, key string) (string, bool) {
	for _, prefix := range []string{key + "=", `"` + key + `":`} {
		i := strings.Index(line, prefix)
		if i < 0 {
			continue
		}
		rest := strings.TrimPrefix(line[i+len(prefix):], `"`)
		if end := strings.IndexAny(rest, ` ",}`); end >= 0 {
			rest = rest[:end]
		}
		return rest, true
	}
	return "", false
}

// WaitFor polls cond every interval until it returns true or timeout passes.
func WaitFor(ctx context.Context, timeout, interval time.Duration, cond func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		ok, err := cond()
		if ok {
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("timed out after %v: %w", timeout, lastErr)
			}
			return fmt.Errorf("timed out after %v", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
