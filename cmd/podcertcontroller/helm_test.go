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

package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

func TestHelmControllerInstallation(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "helm", "template", "certificates", "../../kagent-charts/substrate-podcert", "-n", "certificate-system", "--set", "global.imageRegistry=mirror.example", "--set", "image.tag=test", "--set", "postgresClientNamespace=application-system", "--set", "postgresClientServiceAccount=application-api").CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	found := false
	for _, doc := range strings.Split(string(out), "\n---\n") {
		var resource struct {
			metav1.TypeMeta `json:",inline"`
			Metadata        metav1.ObjectMeta     `json:"metadata"`
			Spec            appsv1.DeploymentSpec `json:"spec"`
			Subjects        []rbacv1.Subject      `json:"subjects"`
		}
		if err := yaml.Unmarshal([]byte(doc), &resource); err != nil {
			t.Fatal(err)
		}
		if resource.Metadata.Namespace != "" && resource.Metadata.Namespace != "certificate-system" {
			t.Errorf("%s/%s has namespace %q", resource.Kind, resource.Metadata.Name, resource.Metadata.Namespace)
		}
		for _, subject := range resource.Subjects {
			if subject.Kind == "ServiceAccount" && subject.Namespace != "certificate-system" {
				t.Errorf("%s references service account in %q", resource.Kind, subject.Namespace)
			}
		}
		if resource.Kind != "Deployment" {
			continue
		}
		found = true
		pod := resource.Spec.Template.Spec
		if len(pod.Containers) != 1 || pod.Containers[0].Image != "mirror.example/kagent-dev/substrate/podcertcontroller:test" {
			t.Fatalf("unexpected controller containers: %+v", pod.Containers)
		}
		if !slices.Contains(pod.Containers[0].Args, "--postgres-client-namespace=application-system") {
			t.Fatal("controller is missing the configured PostgreSQL client namespace")
		}
		if !slices.Contains(pod.Containers[0].Args, "--postgres-client-service-account=application-api") {
			t.Fatal("controller is missing the configured PostgreSQL client service account")
		}
		for _, arg := range pod.Containers[0].Args {
			name, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			if pflag.Lookup(name) == nil {
				t.Errorf("unknown controller flag %q", name)
			}
		}
		if len(pod.Volumes) != 1 || pod.Volumes[0].Projected == nil {
			t.Fatalf("controller must bootstrap from CA-pool Secrets: %+v", pod.Volumes)
		}
		sources := pod.Volumes[0].Projected.Sources
		if len(sources) != 3 {
			t.Fatalf("got %d CA-pool sources", len(sources))
		}
		for _, source := range sources {
			if source.Secret == nil {
				t.Fatalf("controller depends on non-Secret projection: %+v", source)
			}
		}
	}
	if !found {
		t.Fatal("missing controller deployment")
	}
}

func TestApplicationChartDoesNotInstallCertificateController(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "helm", "template", "substrate", "../../kagent-charts/substrate").CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	for _, doc := range strings.Split(string(out), "\n---\n") {
		var resource struct {
			metav1.TypeMeta `json:",inline"`
			Metadata        metav1.ObjectMeta `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(doc), &resource); err != nil {
			t.Fatal(err)
		}
		if resource.Metadata.Name == "podcertificate-controller" || resource.Metadata.Namespace == "podcertificate-controller-system" {
			t.Fatalf("application chart owns certificate-controller resource %s/%s", resource.Kind, resource.Metadata.Name)
		}
	}
}

func TestHelmControllerResources(t *testing.T) {
	for _, tc := range []struct {
		name, requestCPU, requestMemory, limitCPU, limitMemory string
		override                                               bool
	}{
		{"defaults", "10m", "64Mi", "500m", "256Mi", false},
		{"overrides", "100m", "128Mi", "1", "512Mi", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"template", "substrate-podcert", "../../kagent-charts/substrate-podcert"}
			if tc.override {
				args = append(args, "--set", "resources.requests.cpu="+tc.requestCPU, "--set", "resources.requests.memory="+tc.requestMemory,
					"--set", "resources.limits.cpu="+tc.limitCPU, "--set", "resources.limits.memory="+tc.limitMemory)
			}
			out, err := exec.CommandContext(t.Context(), "helm", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v\n%s", err, out)
			}
			for _, doc := range strings.Split(string(out), "\n---\n") {
				var deployment appsv1.Deployment
				if err := yaml.Unmarshal([]byte(doc), &deployment); err != nil {
					t.Fatal(err)
				}
				if deployment.Kind != "Deployment" {
					continue
				}
				resources := deployment.Spec.Template.Spec.Containers[0].Resources
				if resources.Requests.Cpu().String() != tc.requestCPU || resources.Requests.Memory().String() != tc.requestMemory ||
					resources.Limits.Cpu().String() != tc.limitCPU || resources.Limits.Memory().String() != tc.limitMemory {
					t.Errorf("unexpected controller resources: %+v", resources)
				}
				return
			}
			t.Fatal("missing controller deployment")
		})
	}
}
