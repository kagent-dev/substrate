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
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	atev1 "go.ate.dev/substrate/api/infra/k8s/ate/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

func TestHelmImageCredentialProvider(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	const providerConfig = `apiVersion: kubelet.config.k8s.io/v1
kind: CredentialProviderConfig
providers: []`
	for _, tc := range []struct {
		name, config, configYAML, binDir string
		wantError                        string
	}{
		{name: "public registries"},
		{name: "node provider", config: "/etc/srv/kubernetes/cri_auth_config.yaml", binDir: "/home/kubernetes/bin"},
		{name: "chart provided config", configYAML: providerConfig, binDir: "/home/kubernetes/bin"},
		{name: "missing bin directory", config: "/etc/provider.yaml", wantError: "must be set together"},
		{name: "chart provided config without bin directory", configYAML: providerConfig, wantError: "must be set together"},
		{name: "missing config", binDir: "/opt/providers", wantError: "must be set together"},
		{
			name:       "both config sources",
			config:     "/etc/provider.yaml",
			configYAML: providerConfig,
			binDir:     "/opt/providers",
			wantError:  "set only one of",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.CommandContext(t.Context(), "helm", "template", "substrate", "../../charts/substrate",
				"--show-only", "templates/atelet.yaml",
				"--set-string", "atelet.imageCredentialProviderConfig="+tc.config,
				"--set-string", "atelet.imageCredentialProviderConfigYAML="+tc.configYAML,
				"--set-string", "atelet.imageCredentialProviderBinDir="+tc.binDir).CombinedOutput()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(string(out), tc.wantError) {
					t.Fatalf("render rejected provider config with %q: %v\n%s", tc.wantError, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("render: %v\n%s", err, out)
			}
			var pod *corev1.PodSpec
			var configMap *corev1.ConfigMap
			for _, doc := range strings.Split(string(out), "\n---\n") {
				var ds appsv1.DaemonSet
				if err := yaml.Unmarshal([]byte(doc), &ds); err != nil {
					t.Fatal(err)
				}
				if ds.Kind == "DaemonSet" {
					pod = &ds.Spec.Template.Spec
				}
				var cm corev1.ConfigMap
				if err := yaml.Unmarshal([]byte(doc), &cm); err != nil {
					t.Fatal(err)
				}
				if cm.Kind == "ConfigMap" {
					configMap = &cm
				}
			}
			if (configMap != nil) != (tc.configYAML != "") {
				t.Fatalf("ConfigMap presence does not match provider configuration: %v", configMap)
			}
			if configMap != nil {
				if got := strings.TrimRight(configMap.Data["config.yaml"], "\n"); got != tc.configYAML {
					t.Errorf("ConfigMap carries %q, want the configured provider config", got)
				}
				if configMap.Name != "atelet-image-credential-provider" {
					t.Errorf("ConfigMap is named %q", configMap.Name)
				}
			}
			if pod == nil || len(pod.Containers) != 1 {
				t.Fatal("expected atelet DaemonSet with one container")
			}
			container := pod.Containers[0]
			for _, arg := range container.Args {
				if strings.HasPrefix(arg, "--gcp-auth-for-image-pulls") {
					t.Fatal("chart passes the removed GCP authentication flag")
				}
			}
			for _, binding := range []struct{ name, flag, mount, host string }{
				{"image-credential-provider-config", "--image-credential-provider-config", "/run/image-credential-provider/config.yaml", tc.config},
				{"image-credential-provider-bin", "--image-credential-provider-bin-dir", "/run/image-credential-provider/bin", tc.binDir},
			} {
				enabled := tc.config != "" || tc.configYAML != ""
				if slices.Contains(container.Args, binding.flag+"="+binding.mount) != enabled {
					t.Errorf("%s flag does not match provider configuration", binding.flag)
				}
				mountIndex := slices.IndexFunc(container.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == binding.name })
				volumeIndex := slices.IndexFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == binding.name })
				if (mountIndex >= 0) != enabled || (volumeIndex >= 0) != enabled {
					t.Fatalf("%s mount/volume presence does not match provider configuration", binding.name)
				}
				if enabled {
					mount := container.VolumeMounts[mountIndex]
					volume := pod.Volumes[volumeIndex]
					if mount.MountPath != binding.mount || !mount.ReadOnly {
						t.Errorf("%s must mount read-only at the flag's path", binding.name)
					}
					// An empty host path means the chart supplied the config itself.
					if binding.host == "" {
						if volume.ConfigMap == nil || configMap == nil || volume.ConfigMap.Name != configMap.Name || mount.SubPath != "config.yaml" {
							t.Errorf("%s must project the chart's ConfigMap onto the flag's path", binding.name)
						}
					} else if volume.HostPath == nil || volume.HostPath.Path != binding.host || mount.SubPath != "" {
						t.Errorf("%s must mount the configured host path at the flag's path", binding.name)
					}
				}
			}
		})
	}
}

func TestHelmPullSecretCredentialProvider(t *testing.T) {
	const wantConfig = `apiVersion: kubelet.config.k8s.io/v1
kind: CredentialProviderConfig
providers:
- name: pull-secret-credential-provider
  apiVersion: credentialprovider.kubelet.k8s.io/v1
  matchImages:
  - registry.example.com
  - '*.registry.example.com'
  defaultCacheDuration: 5m
  args:
  - --docker-config=/run/pull-secrets/robot/.dockerconfigjson
  - --docker-config=/run/pull-secrets/global-robot/.dockerconfigjson`
	matchImages := []string{
		"--set", "atelet.pullSecretMatchImages[0]=registry.example.com",
		"--set", "atelet.pullSecretMatchImages[1]=*.registry.example.com",
	}
	pullSecrets := []string{"--set", "imagePullSecrets[0].name=robot", "--set", "global.imagePullSecrets[0].name=global-robot"}
	for _, tc := range []struct {
		name            string
		args            []string
		wantPullSecrets bool
		wantCA          bool
		wantError       string
	}{
		{name: "pull secrets", args: slices.Concat(matchImages, pullSecrets), wantPullSecrets: true},
		{name: "registry CA bundle", args: []string{"--set", "atelet.registryCABundle.configMap=registry-ca", "--set", "atelet.registryCABundle.key=bundle.pem"}, wantCA: true},
		{
			name:            "both",
			args:            slices.Concat(matchImages, pullSecrets, []string{"--set", "atelet.registryCABundle.configMap=registry-ca", "--set", "atelet.registryCABundle.key=bundle.pem"}),
			wantPullSecrets: true,
			wantCA:          true,
		},
		{name: "pull secrets missing", args: matchImages, wantError: "needs the docker-registry Secrets in imagePullSecrets"},
		{name: "match images not a list", args: slices.Concat([]string{"--set", "atelet.pullSecretMatchImages=registry.example.com"}, pullSecrets), wantError: "must be a list"},
		{name: "match images with a scheme", args: slices.Concat([]string{"--set", "atelet.pullSecretMatchImages[0]=https://registry.example.com"}, pullSecrets), wantError: "must not have a scheme"},
		{
			name:      "node provider too",
			args:      slices.Concat(matchImages, pullSecrets, []string{"--set", "atelet.imageCredentialProviderConfig=/etc/provider.yaml", "--set", "atelet.imageCredentialProviderBinDir=/opt/providers"}),
			wantError: "set only one of atelet.pullSecretMatchImages",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.CommandContext(t.Context(), "helm", slices.Concat([]string{"template", "substrate", "../../charts/substrate",
				"--show-only", "templates/atelet.yaml"}, tc.args)...).CombinedOutput()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(string(out), tc.wantError) {
					t.Fatalf("render error = %v, want %q\n%s", err, tc.wantError, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("render: %v\n%s", err, out)
			}
			var pod *corev1.PodSpec
			var configMap *corev1.ConfigMap
			for _, doc := range strings.Split(string(out), "\n---\n") {
				var ds appsv1.DaemonSet
				if err := yaml.Unmarshal([]byte(doc), &ds); err != nil {
					t.Fatal(err)
				}
				if ds.Kind == "DaemonSet" {
					pod = &ds.Spec.Template.Spec
				}
				var cm corev1.ConfigMap
				if err := yaml.Unmarshal([]byte(doc), &cm); err != nil {
					t.Fatal(err)
				}
				if cm.Kind == "ConfigMap" {
					configMap = &cm
				}
			}
			if pod == nil {
				t.Fatal("expected the atelet DaemonSet")
			}
			atelet := pod.Containers[0]
			volume := func(name string) *corev1.Volume {
				i := slices.IndexFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == name })
				if i < 0 {
					return nil
				}
				return &pod.Volumes[i]
			}
			mountPath := func(c corev1.Container, name string) string {
				i := slices.IndexFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == name && m.ReadOnly == (c.Name == "atelet") })
				if i < 0 {
					return ""
				}
				return c.VolumeMounts[i].MountPath
			}

			installer := slices.IndexFunc(pod.InitContainers, func(c corev1.Container) bool { return c.Name == "pull-secret-credential-provider" })
			if (installer >= 0) != tc.wantPullSecrets || (configMap != nil) != tc.wantPullSecrets {
				t.Fatalf("provider installer and config presence do not match pull secrets: installer %d, config %v", installer, configMap)
			}
			if tc.wantPullSecrets {
				init := pod.InitContainers[installer]
				if init.Image != "ghcr.io/kagent-dev/substrate/pull-secret-credential-provider:0.1.0" ||
					!slices.Equal(init.Args, []string{"install", "/run/image-credential-provider/bin"}) ||
					mountPath(init, "image-credential-provider-bin") != "/run/image-credential-provider/bin" {
					t.Errorf("installer does not copy the provider into the bin volume: %+v", init)
				}
				if got := strings.TrimRight(configMap.Data["config.yaml"], "\n"); got != wantConfig {
					t.Errorf("provider config:\n%s\nwant:\n%s", got, wantConfig)
				}
				for _, arg := range []string{
					"--image-credential-provider-config=/run/image-credential-provider/config.yaml",
					"--image-credential-provider-bin-dir=/run/image-credential-provider/bin",
				} {
					if !slices.Contains(atelet.Args, arg) {
						t.Errorf("atelet is missing %s", arg)
					}
				}
				if v := volume("image-credential-provider-bin"); v == nil || v.EmptyDir == nil {
					t.Errorf("provider bin volume must be an emptyDir, got %+v", v)
				}
				if mountPath(atelet, "image-credential-provider-bin") != "/run/image-credential-provider/bin" {
					t.Error("atelet must mount the provider bin volume read-only")
				}
				for i, secret := range []string{"robot", "global-robot"} {
					name := fmt.Sprintf("pull-secret-%d", i)
					v := volume(name)
					if v == nil || v.Secret == nil || v.Secret.SecretName != secret ||
						!slices.Equal(v.Secret.Items, []corev1.KeyToPath{{Key: ".dockerconfigjson", Path: ".dockerconfigjson"}}) {
						t.Errorf("volume %s must project the .dockerconfigjson of Secret %s, got %+v", name, secret, v)
					}
					if got := mountPath(atelet, name); got != "/run/pull-secrets/"+secret {
						t.Errorf("Secret %s is mounted read-only at %q", secret, got)
					}
				}
			}

			wantEnv := corev1.EnvVar{Name: "SSL_CERT_DIR", Value: "/run/registry-ca-bundle"}
			if slices.Contains(atelet.Env, wantEnv) != tc.wantCA {
				t.Errorf("SSL_CERT_DIR presence does not match the CA bundle: %v", atelet.Env)
			}
			v := volume("registry-ca-bundle")
			if (v != nil) != tc.wantCA {
				t.Fatalf("CA bundle volume presence does not match the CA bundle: %+v", v)
			}
			if tc.wantCA {
				if v.ConfigMap == nil || v.ConfigMap.Name != "registry-ca" ||
					!slices.Equal(v.ConfigMap.Items, []corev1.KeyToPath{{Key: "bundle.pem", Path: "ca.crt"}}) {
					t.Errorf("CA bundle volume must project the ConfigMap key, got %+v", v)
				}
				if mountPath(atelet, "registry-ca-bundle") != "/run/registry-ca-bundle" {
					t.Error("atelet must mount the CA bundle read-only at SSL_CERT_DIR")
				}
			}
		})
	}
}

func TestHelmSandboxAssetStorage(t *testing.T) {
	for _, tc := range []struct {
		name, backend string
		rustfs        bool
	}{
		{name: "rustfs", backend: "s3", rustfs: true},
		{name: "external s3", backend: "s3"},
		{name: "gcs", backend: "gcs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"template", "substrate", "../../charts/substrate", "--show-only", "templates/atelet.yaml",
				"--set", "atelet.storageBackend=" + tc.backend,
				"--set", "objectStorePlugin.extraEnv[0].name=AWS_REGION",
				"--set", "objectStorePlugin.extraEnv[0].value=us-west-2"}
			if !tc.rustfs {
				args = append(args, "--set", "rustfs.enabled=false", "--set", "ateApi.snapshotLocation=gs://external-snapshots/")
			}
			out, err := exec.CommandContext(t.Context(), "helm", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v\n%s", err, out)
			}
			var pod *corev1.PodSpec
			for _, doc := range strings.Split(string(out), "\n---\n") {
				var ds appsv1.DaemonSet
				if err := yaml.Unmarshal([]byte(doc), &ds); err != nil {
					t.Fatal(err)
				}
				if ds.Kind == "DaemonSet" {
					pod = &ds.Spec.Template.Spec
				}
			}
			if pod == nil || len(pod.Containers) != 1 || len(pod.InitContainers) != 1 {
				t.Fatal("expected atelet with one object-store plugin sidecar")
			}
			for _, env := range pod.Containers[0].Env {
				if env.Name == "ATE_STORAGE_BACKEND" || strings.HasPrefix(env.Name, "AWS_") {
					t.Errorf("atelet receives plugin storage setting %s", env.Name)
				}
			}
			plugin := pod.InitContainers[0]
			if !slices.Contains(plugin.Env, corev1.EnvVar{Name: "ATE_STORAGE_BACKEND", Value: tc.backend}) ||
				!slices.Contains(plugin.Env, corev1.EnvVar{Name: "AWS_REGION", Value: "us-west-2"}) {
				t.Errorf("object-store plugin is missing configured storage settings: %v", plugin.Env)
			}
			for _, arg := range []string{"--asset-staging-dir=/var/lib/objectstore-plugin/asset-staging", "--asset-staging-capacity=8Gi"} {
				if !slices.Contains(plugin.Args, arg) {
					t.Errorf("object-store plugin is missing %s", arg)
				}
			}
			mount := corev1.VolumeMount{Name: "asset-staging", MountPath: "/var/lib/objectstore-plugin/asset-staging"}
			if !slices.ContainsFunc(plugin.VolumeMounts, func(m corev1.VolumeMount) bool {
				return m.Name == mount.Name && m.MountPath == mount.MountPath && !m.ReadOnly
			}) {
				t.Error("object-store plugin cannot access asset staging")
			}
			for _, m := range pod.Containers[0].VolumeMounts {
				if m.Name == mount.Name {
					t.Error("atelet can access unverified staged assets")
				}
			}
			i := slices.IndexFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == mount.Name })
			if i < 0 || pod.Volumes[i].EmptyDir == nil || pod.Volumes[i].EmptyDir.SizeLimit != nil {
				t.Error("asset staging needs an emptyDir without an eviction size limit")
			}
		})
	}
}

func TestHelmGVisorSandboxConfigMatchesManifest(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "helm", "template", "substrate", "../../charts/substrate",
		"--show-only", "templates/sandboxconfig-gvisor.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile("../../manifests/ate-install/sandboxconfig-gvisor.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var got, want atev1.SandboxConfig
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(manifest, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Spec, want.Spec) {
		t.Errorf("Helm sandbox config must match the runtime assets in the upstream manifest: got %+v, want %+v", got.Spec, want.Spec)
	}
}

// helmTemplate returns the objects helm template renders. Comparing objects
// rather than text ignores the whitespace that differs between Helm versions.
func helmTemplate(t *testing.T, args ...string) []unstructured.Unstructured {
	t.Helper()
	var stderr strings.Builder
	cmd := exec.CommandContext(t.Context(), "helm", append([]string{"template"}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template %v: %v\n%s", args, err, stderr.String())
	}
	var objs []unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		var obj map[string]any
		if err := decoder.Decode(&obj); errors.Is(err, io.EOF) {
			return objs
		} else if err != nil {
			t.Fatal(err)
		}
		if obj != nil {
			objs = append(objs, unstructured.Unstructured{Object: obj})
		}
	}
}

func TestHelmAteletChartMatchesSubstrateChart(t *testing.T) {
	// substrate-atelet configures object storage under objectStore. The
	// substrate chart gets the same env through objectStorePlugin.extraEnv.
	noRustFS := []string{"--set", "rustfs.enabled=false", "--set", "ateApi.snapshotLocation=gs://snapshots/"}
	for _, tc := range []struct {
		name, release, namespace  string
		shared, substrate, atelet []string
	}{
		{name: "defaults", release: "substrate", namespace: "ate-system", substrate: noRustFS},
		{
			name:      "gcs",
			release:   "substrate",
			namespace: "ate-system",
			substrate: append([]string{"--set", "atelet.storageBackend=gcs"}, noRustFS...),
			atelet:    []string{"--set", "objectStore.backend=gcs"},
		},
		{
			name:      "custom values",
			release:   "team",
			namespace: "custom",
			shared: []string{
				"--set", "preview[0]=ALL",
				"--set", "otel.endpoint=http://collector:4317",
				"--set", "atelet.nodeSelector.pool=agents",
				"--set", "image.tag=test",
				"--set", "imagePullSecrets[0].name=registry-login",
				"--set", "atelet.pullSecretMatchImages[0]=registry.example.com",
				"--set", "atelet.registryCABundle.configMap=registry-ca",
			},
			substrate: append([]string{"--set-json", `objectStorePlugin.extraEnv=[
				{"name": "AWS_REGION", "value": "us-east-1"},
				{"name": "AWS_ENDPOINT_URL", "value": "http://store:9000"},
				{"name": "AWS_S3_USE_PATH_STYLE", "value": "true"},
				{"name": "AWS_ACCESS_KEY_ID", "valueFrom": {"secretKeyRef": {"name": "store", "key": "AWS_ACCESS_KEY_ID"}}},
				{"name": "AWS_SECRET_ACCESS_KEY", "valueFrom": {"secretKeyRef": {"name": "store", "key": "AWS_SECRET_ACCESS_KEY"}}}]`},
				noRustFS...),
			atelet: []string{
				"--set", "objectStore.region=us-east-1",
				"--set", "objectStore.endpoint=http://store:9000",
				"--set", "objectStore.pathStyle=true",
				"--set", "objectStore.credentialsSecret=store",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := helmTemplate(t, slices.Concat([]string{tc.release, "../../charts/substrate", "-n", tc.namespace,
				"--show-only", "templates/atelet.yaml"}, tc.shared, tc.substrate)...)
			got := helmTemplate(t, slices.Concat([]string{"atelet", "../../charts/substrate-atelet", "-n", tc.namespace,
				"--set", "substrateReleaseName=" + tc.release}, tc.shared, tc.atelet)...)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("substrate-atelet renders a different atelet than the substrate chart (-substrate +substrate-atelet):\n%s", diff)
			}
		})
	}
}

func TestHelmAteletOptOut(t *testing.T) {
	for _, obj := range helmTemplate(t, "substrate", "../../charts/substrate", "--set", "atelet.enabled=false") {
		kind, name := obj.GetKind(), obj.GetName()
		// The NetworkPolicy still guards an atelet installed by substrate-atelet.
		if kind == "DaemonSet" || kind == "PriorityClass" ||
			(kind != "NetworkPolicy" && strings.HasPrefix(name, "atelet")) {
			t.Errorf("atelet.enabled=false still renders %s %s", kind, name)
		}
	}
}
