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
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"go.ate.dev/substrate/kagente2e/forktest"
)

// kubeVersion matches internal/testenv.
const kubeVersion = "1.36.x"

var (
	repoRoot   string
	ateSetup   string
	kubeconfig string
	kube       kubernetes.Interface
)

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		fmt.Fprintln(os.Stderr, "skipping envtest-backed package in -short mode")
		os.Exit(0)
	}
	os.Exit(run(m))
}

func run(m *testing.M) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var err error
	repoRoot, err = forktest.RepoRoot()
	if err != nil {
		return fail(err)
	}
	dir, err := os.MkdirTemp("", "atesetup")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(dir)

	ateSetup = filepath.Join(dir, "ate-setup")
	build := exec.Command("go", "build", "-o", ateSetup, "./cmd/ate-setup")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		return fail(fmt.Errorf("building ate-setup: %v\n%s", err, out))
	}

	assets := exec.Command("bash", filepath.Join(repoRoot, "hack", "run-tool.sh"), "setup-envtest", "use", kubeVersion, "--print", "path")
	assets.Dir = repoRoot
	assets.Stderr = os.Stderr
	binDir, err := assets.Output()
	if err != nil {
		return fail(fmt.Errorf("setup-envtest: %w", err))
	}
	env := &envtest.Environment{BinaryAssetsDirectory: strings.TrimSpace(string(binDir))}
	cfg, err := env.Start()
	if err != nil {
		return fail(fmt.Errorf("starting envtest: %w", err))
	}
	defer func() {
		if err := env.Stop(); err != nil {
			fmt.Fprintf(os.Stderr, "stopping envtest: %v\n", err)
		}
	}()
	admin, err := env.AddUser(envtest.User{Name: "admin", Groups: []string{"system:masters"}}, cfg)
	if err != nil {
		return fail(err)
	}
	raw, err := admin.KubeConfig()
	if err != nil {
		return fail(err)
	}
	kubeconfig = filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(kubeconfig, raw, 0o600); err != nil {
		return fail(err)
	}
	kube, err = kubernetes.NewForConfig(cfg)
	if err != nil {
		return fail(err)
	}
	return m.Run()
}

// settingEnv are environment variables ate-setup reads settings from. They
// are cleared so a developer's shell can't change what a test checks.
var settingEnv = []string{
	"ACTOR_JWT_ALGORITHM", "ATE_NAMESPACE", "DOCKER_BUILD_FLAGS", "KO_DEFAULTPLATFORMS", "ATE_PUBLISH_OVERWRITE", "ATE_PUBLISH_SOURCE_URL",
	"KO_DOCKER_REPO", "KUBECONFIG", "KUBECTL_CONTEXT", "PROJECT_ID", "VERSION",
}

// runAteSetup runs the built ate-setup with args from the repository root,
// without the developer environment file, and returns its combined output.
func runAteSetup(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runAteSetupEnv(t, nil, args...)
}

// runAteSetupEnv is runAteSetup with env added to the environment.
func runAteSetupEnv(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, ateSetup, args...)
	cmd.Dir = repoRoot
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(settingEnv, k) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "NO_DEV_ENV=1")
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// createNamespace creates a namespace named after the test, so each test
// starts without the Secrets another one created.
func createNamespace(t *testing.T, name string) {
	t.Helper()
	_, err := kube.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("creating namespace %s: %v", name, err)
	}
}

func secretData(t *testing.T, namespace, name, key string) []byte {
	t.Helper()
	secret, err := kube.CoreV1().Secrets(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("getting Secret %s/%s: %v", namespace, name, err)
	}
	data, ok := secret.Data[key]
	if !ok {
		t.Fatalf("Secret %s/%s has no %q key", namespace, name, key)
	}
	return data
}
