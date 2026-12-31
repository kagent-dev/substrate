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

package forktest

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/e2e"
)

// PauseAtelet stops every atelet process with SIGSTOP, so atelet keeps its
// connections open but answers nothing, as a hung atelet would. It needs kind:
// each node is a docker container named after the node. The returned function
// resumes atelet with SIGCONT and is safe to call more than once; it also runs
// when t ends. It fails t if a paused process that still exists can't be
// resumed, and a later call retries it.
//
// kubelet restarts a paused atelet after its liveness probe fails three times
// 10 seconds apart and the 30-second termination grace period runs out, since
// a stopped process can't act on SIGTERM. That is about a minute on kind, so a
// test must finish its check well before then.
func PauseAtelet(t *testing.T, ctx context.Context) (resume func()) {
	t.Helper()
	clients := e2e.GetClients()
	ns := e2e.SystemNamespace()
	pods, err := clients.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app=atelet"})
	if err != nil {
		t.Fatalf("listing atelet pods in %s: %v", ns, err)
	}
	type process struct{ node, pid string }
	var paused []process
	resume = func() {
		var failed []process
		for _, p := range paused {
			out, err := nodeExec(p.node, "kill", "-CONT", p.pid)
			// kubelet may already have restarted atelet, leaving no such process.
			if err != nil && !strings.Contains(out, "No such process") {
				t.Errorf("resuming atelet pid %s on %s: %v: %s", p.pid, p.node, err, out)
				failed = append(failed, p)
			}
		}
		paused = failed
	}
	t.Cleanup(resume)
	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodRunning {
			continue
		}
		id := ateletContainerID(&pod)
		if id == "" {
			t.Fatalf("atelet pod %s/%s has no running atelet container", ns, pod.Name)
		}
		out, err := nodeExec(pod.Spec.NodeName, "crictl", "inspect", "--output", "go-template", "--template", "{{.info.pid}}", id)
		if err != nil {
			t.Fatalf("finding atelet's pid on %s: %v: %s", pod.Spec.NodeName, err, out)
		}
		pid := strings.TrimSpace(out)
		// Recorded first: a failed docker exec may still have stopped it.
		paused = append(paused, process{pod.Spec.NodeName, pid})
		if out, err := nodeExec(pod.Spec.NodeName, "kill", "-STOP", pid); err != nil {
			t.Fatalf("pausing atelet pid %s on %s: %v: %s", pid, pod.Spec.NodeName, err, out)
		}
	}
	if len(paused) == 0 {
		t.Fatalf("no running atelet pod in %s", ns)
	}
	return resume
}

// ateletContainerID returns the runtime ID of the pod's running atelet
// container, without its runtime prefix.
func ateletContainerID(pod *corev1.Pod) string {
	for _, c := range pod.Status.ContainerStatuses {
		if c.Name == "atelet" && c.State.Running != nil {
			_, id, _ := strings.Cut(c.ContainerID, "://")
			return id
		}
	}
	return ""
}

// nodeExec runs a command in the kind node container named node.
func nodeExec(node string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", append([]string{"exec", node}, args...)...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker exec %s %s: %w", node, strings.Join(args, " "), err)
	}
	return string(out), nil
}
