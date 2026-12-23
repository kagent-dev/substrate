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

// Package forktest runs the fork regression suites on the shared e2e harness.
package forktest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/modfile"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/e2e"
)

// rootModule is the module path of the repository's main module.
const rootModule = "go.ate.dev/substrate"

// Main runs an e2e suite from the substrate repository root.
//
// The harness resolves fixture manifests and ko builds against the nearest
// go.mod above the working directory, which inside a fork test module is the
// module's own go.mod. Moving to the main module first makes
// repository-relative paths such as internal/e2e/fixtures resolve as they do
// for the upstream suites.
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

// RepoRoot returns the substrate repository root: the closest directory at or
// above the working directory whose go.mod declares the main module.
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if modulePath(filepath.Join(dir, "go.mod")) == rootModule {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod declaring module %s at or above the working directory", rootModule)
		}
		dir = parent
	}
}

// modulePath returns the module path a go.mod declares, or "" if the file
// can't be read or parsed.
func modulePath(gomod string) string {
	data, err := os.ReadFile(gomod)
	if err != nil {
		return ""
	}
	return modfile.ModulePath(data)
}

// AteapiStartupFlags returns the flag values each ateapi pod logged at
// startup, keyed by pod name. ateapi logs one "Final flag values" record with
// each flag as a key=value attribute; a value is the raw text after "key=".
//
// kubelet rotates a busy container's log, so a long-running pod may no longer
// have that record. Such pods are logged and left out, and the test is skipped
// when no pod has it.
func AteapiStartupFlags(t *testing.T, ctx context.Context, keys ...string) map[string]map[string]string {
	t.Helper()
	return ateapiStartupFlags(t, ctx, t.Skipf, keys)
}

// RequiredAteapiStartupFlags is AteapiStartupFlags for a lane that installs
// its own cluster just before the test, where ateapi's log can't have rotated
// yet. It fails, rather than skips, when no pod has the startup record, so
// the lane can't pass without checking its install.
func RequiredAteapiStartupFlags(t *testing.T, ctx context.Context, keys ...string) map[string]map[string]string {
	t.Helper()
	return ateapiStartupFlags(t, ctx, t.Fatalf, keys)
}

func ateapiStartupFlags(t *testing.T, ctx context.Context, none func(format string, args ...any), keys []string) map[string]map[string]string {
	t.Helper()
	clients := e2e.GetClients()
	ns := e2e.SystemNamespace()
	pods, err := clients.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("listing pods in %s: %v", ns, err)
	}
	deployment := e2e.ResourceName("ate-api-server")
	out := map[string]map[string]string{}
	running := 0
	for _, pod := range pods.Items {
		if !strings.HasPrefix(pod.Name, deployment+"-") || pod.Status.Phase != corev1.PodRunning {
			continue
		}
		container := ateapiContainer(&pod)
		raw, err := clients.K8s.CoreV1().Pods(ns).GetLogs(pod.Name, &corev1.PodLogOptions{Container: container}).Do(ctx).Raw()
		if err != nil {
			t.Fatalf("reading logs of %s/%s: %v", ns, pod.Name, err)
		}
		running++
		values, ok := startupFlags(string(raw), keys...)
		if !ok {
			t.Logf("%s/%s no longer has its %q log record, likely because kubelet rotated its log; not checking it", ns, pod.Name, startupRecord)
			continue
		}
		out[pod.Name] = values
	}
	if running == 0 {
		t.Fatalf("no running %s pods in %s", deployment, ns)
	}
	if len(out) == 0 {
		none("no running %s pod in %s still has its %q log record", deployment, ns, startupRecord)
	}
	return out
}

// startupRecord is the message of ateapi's startup log record of flag values.
const startupRecord = "Final flag values"

// startupFlags returns keys' values from the startup record in an ateapi
// log, and false when the log no longer has that record. A key missing from
// the record is missing from the result.
func startupFlags(log string, keys ...string) (map[string]string, bool) {
	for line := range strings.SplitSeq(log, "\n") {
		if !strings.Contains(line, startupRecord) {
			continue
		}
		values := map[string]string{}
		for _, key := range keys {
			if v, ok := attr(line, key); ok {
				values[key] = v
			}
		}
		return values, true
	}
	return nil, false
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
