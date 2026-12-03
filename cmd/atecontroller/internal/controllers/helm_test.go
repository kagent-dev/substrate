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

package controllers

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/loader/archive"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	releasev1 "helm.sh/helm/v4/pkg/release/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	chartsfs "go.ate.dev/substrate/charts"
)

// TestHelmOpenShiftSCC checks that the SCC the charts render for OpenShift
// allows every capability that atelet and both worker runtimes add, and every
// volume type that atelet mounts. SCC admission refuses a pod that asks for
// anything else. The test lives here to read the worker capability lists.
func TestHelmOpenShiftSCC(t *testing.T) {
	type securityContextConstraints struct {
		Kind                string              `json:"kind"`
		AllowedCapabilities []corev1.Capability `json:"allowedCapabilities"`
		Volumes             []string            `json:"volumes"`
	}
	type capabilityAdd struct {
		pod  string
		caps []corev1.Capability
	}
	// A credential provider config adds a volume: a host file, or a ConfigMap
	// the chart renders from the YAML value.
	credentialProvider := func(key, config string) map[string]any {
		return map[string]any{"atelet": map[string]any{
			key:                             config,
			"imageCredentialProviderBinDir": "/home/kubernetes/bin",
		}}
	}
	for _, tc := range []struct {
		name, chart string
		values      map[string]any
	}{
		{name: "substrate", chart: "substrate"},
		{name: "substrate with host credential provider config", chart: "substrate",
			values: credentialProvider("imageCredentialProviderConfig", "/etc/srv/kubernetes/cri_auth_config.yaml")},
		{name: "substrate with credential provider config", chart: "substrate",
			values: credentialProvider("imageCredentialProviderConfigYAML", "kind: CredentialProviderConfig")},
		{name: "substrate-atelet", chart: "substrate-atelet"},
		{name: "substrate-atelet with host credential provider config", chart: "substrate-atelet",
			values: credentialProvider("imageCredentialProviderConfig", "/etc/srv/kubernetes/cri_auth_config.yaml")},
		{name: "substrate-atelet with credential provider config", chart: "substrate-atelet",
			values: credentialProvider("imageCredentialProviderConfigYAML", "kind: CredentialProviderConfig")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var scc *securityContextConstraints
			var pod *corev1.PodSpec
			for _, doc := range strings.Split(renderOpenShift(t, tc.chart, tc.values), "\n---\n") {
				var obj securityContextConstraints
				if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
					t.Fatal(err)
				}
				switch obj.Kind {
				case "SecurityContextConstraints":
					scc = &obj
				case "DaemonSet":
					var ds appsv1.DaemonSet
					if err := yaml.Unmarshal([]byte(doc), &ds); err != nil {
						t.Fatal(err)
					}
					pod = &ds.Spec.Template.Spec
				}
			}
			if scc == nil || pod == nil {
				t.Fatal("expected an SCC and the atelet DaemonSet")
			}

			adds := []capabilityAdd{
				{"the gVisor worker", workerGvisorCapabilities},
				{"the microVM worker", workerMicroVMCapabilities},
			}
			for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
				if c.SecurityContext != nil && c.SecurityContext.Capabilities != nil {
					adds = append(adds, capabilityAdd{"atelet's " + c.Name + " container", c.SecurityContext.Capabilities.Add})
				}
			}
			for _, add := range adds {
				for _, capability := range add.caps {
					if !slices.Contains(scc.AllowedCapabilities, capability) {
						t.Errorf("%s adds %s, which the SCC does not allow", add.pod, capability)
					}
				}
			}

			for _, v := range pod.Volumes {
				// SCCs name each volume type the charts use after its source field.
				source, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&v.VolumeSource)
				if err != nil {
					t.Fatal(err)
				}
				for volumeType := range source {
					if !slices.Contains(scc.Volumes, volumeType) {
						t.Errorf("atelet mounts %s volume %s, which the SCC does not allow", volumeType, v.Name)
					}
				}
			}
		})
	}
}

// renderOpenShift renders a chart as `helm template --api-versions
// security.openshift.io/v1` does. It reads the embedded charts rather than
// running helm on the chart directory, because go test caches a passing
// result against the files the test process reads, and a child process's
// reads are not among them.
func renderOpenShift(t *testing.T, chart string, values map[string]any) string {
	t.Helper()
	var files []*archive.BufferedFile
	err := fs.WalkDir(chartsfs.FS, chart, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(chartsfs.FS, path)
		files = append(files, &archive.BufferedFile{Name: strings.TrimPrefix(path, chart+"/"), Data: data})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := loader.LoadFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	install := action.NewInstall(action.NewConfiguration())
	install.DryRunStrategy = action.DryRunClient
	install.ReleaseName = chart
	install.Namespace = "default"
	install.APIVersions = common.VersionSet{"security.openshift.io/v1"}
	rel, err := install.RunWithContext(t.Context(), ch, values)
	if err != nil {
		t.Fatalf("render %s: %v", chart, err)
	}
	release, ok := rel.(*releasev1.Release)
	if !ok {
		t.Fatalf("render %s: unexpected release type %T", chart, rel)
	}
	return release.Manifest
}
