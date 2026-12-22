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
	"io"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestProviderManifests(t *testing.T) {
	for _, tc := range []struct {
		name, tool, namespace, prefix string
		image                         string
		args                          []string
	}{
		{name: "default", tool: "helm", namespace: "ate-system", args: []string{"template", "substrate", "../../../kagent-charts/substrate", "-n", "ate-system"}},
		{name: "custom release", tool: "helm", namespace: "custom", prefix: "test-",
			args: []string{"template", "test", "../../../kagent-charts/substrate", "-n", "custom", "--set", "credentialProvider.namespacePolicies[0].atespace=team-a", "--set", "credentialProvider.namespacePolicies[0].allowedNamespaces[0]=ns1"}},
		{name: "kustomize", tool: "kubectl", namespace: "ate-system",
			args: []string{"kustomize", "../../../manifests/egress-credential-injection"}},
		{name: "CI images", tool: "helm", namespace: "ate-system",
			image: "localhost:5001/kagent-dev/substrate/kubernetes-secrets:helm-e2e",
			args:  []string{"template", "substrate", "../../../kagent-charts/substrate", "-n", "ate-system", "--set", "image.registry=localhost:5001", "--set", "image.tag=helm-e2e"}},
		{name: "global images", tool: "helm", namespace: "ate-system",
			image: "mirror.example/custom/substrate/kubernetes-secrets:test",
			args: []string{"template", "substrate", "../../../kagent-charts/substrate", "-n", "ate-system",
				"--set", "image.repository=custom/substrate", "--set", "image.tag=test", "--set", "global.imageRegistry=mirror.example",
				"--set", "imagePullSecrets[0].name=local", "--set", "global.imagePullSecrets[0].name=global", "--set", "global.imagePullPolicy=Always"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := exec.LookPath(tc.tool); err != nil {
				t.Skipf("%s is not installed", tc.tool)
			}
			data, err := exec.CommandContext(t.Context(), tc.tool, tc.args...).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v\n%s", err, data)
			}
			decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
			var providerFound, portFound, policyFound, accountFound bool
			var roleFound, bindingFound, networkPolicyFound bool
			for {
				var doc struct {
					Kind     string
					Metadata metav1.ObjectMeta
					Spec     struct {
						Template    corev1.PodTemplateSpec
						Ports       []corev1.ServicePort
						PodSelector metav1.LabelSelector
						PolicyTypes []networkingv1.PolicyType
						Ingress     []networkingv1.NetworkPolicyIngressRule
					}
					Data     map[string]string
					Rules    []rbacv1.PolicyRule
					RoleRef  rbacv1.RoleRef
					Subjects []rbacv1.Subject
				}
				if err := decoder.Decode(&doc); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if tc.tool == "helm" && doc.Kind == "Deployment" {
					for _, container := range doc.Spec.Template.Spec.Containers {
						var required []string
						switch container.Name {
						case "ate-api-server":
							required = []string{"--atelet-service-account=" + tc.prefix + "atelet"}
						case "ate-controller":
							required = []string{
								"--atelet-service-account=" + tc.prefix + "atelet",
								"--router-service-account=" + tc.prefix + "atenet-router",
							}
							if !slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool {
								return env.Name == "POD_NAMESPACE" && env.ValueFrom != nil &&
									env.ValueFrom.FieldRef != nil && env.ValueFrom.FieldRef.FieldPath == "metadata.namespace"
							}) {
								t.Error("controller must resolve worker identities from its pod namespace")
							}
						case "atenet-router":
							required = []string{"--router-service-name=" + tc.prefix + "atenet-router"}
						}
						for _, arg := range required {
							if !slices.Contains(container.Args, arg) {
								t.Errorf("%s missing %s", container.Name, arg)
							}
						}
					}
				}
				switch doc.Kind {
				case "NetworkPolicy":
					if doc.Metadata.Name != tc.prefix+"k8s-credential-provider" {
						continue
					}
					networkPolicyFound = true
					want := networkingv1.NetworkPolicySpec{
						PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": tc.prefix + "k8s-credential-provider"}},
						PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
						Ingress: []networkingv1.NetworkPolicyIngressRule{{
							From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": tc.prefix + "atenet-egress"}}}},
							Ports: []networkingv1.NetworkPolicyPort{{Protocol: new(corev1.ProtocolTCP), Port: new(intstr.FromInt32(50051))}},
						}},
					}
					got := networkingv1.NetworkPolicySpec{PodSelector: doc.Spec.PodSelector, PolicyTypes: doc.Spec.PolicyTypes, Ingress: doc.Spec.Ingress}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("provider network policy = %#v, want %#v", got, want)
					}
				case "ServiceAccount":
					if doc.Metadata.Name == tc.prefix+"k8s-credential-provider" {
						accountFound = true
					}
				case "Deployment":
					if doc.Metadata.Name != tc.prefix+"k8s-credential-provider" {
						continue
					}
					pod := doc.Spec.Template.Spec
					if pod.ServiceAccountName != tc.prefix+"k8s-credential-provider" {
						t.Fatalf("unexpected ServiceAccount %q", pod.ServiceAccountName)
					}
					for _, container := range pod.Containers {
						if container.Name != "k8s-credential-provider" {
							continue
						}
						providerFound = true
						if tc.image != "" && container.Image != tc.image {
							t.Errorf("image = %q, want %q", container.Image, tc.image)
						}
						if tc.name == "global images" {
							if container.ImagePullPolicy != corev1.PullAlways {
								t.Errorf("imagePullPolicy = %q, want Always", container.ImagePullPolicy)
							}
							for _, name := range []string{"local", "global"} {
								if !slices.Contains(pod.ImagePullSecrets, corev1.LocalObjectReference{Name: name}) {
									t.Errorf("missing imagePullSecret %q", name)
								}
							}
						}
						args := strings.Join(container.Args, " ")
						for _, required := range []string{
							"--listen-address=:50051", "--metrics-address=:9090", "--health-address=:9091",
							"--injector-identity=spiffe://cluster.local/ns/" + tc.namespace + "/sa/" + tc.prefix + "atenet-egress",
							"--server-cred-bundle=/run/servicedns.podcert.ate.dev/credential-bundle.pem",
							"--client-ca-file=/run/podidentity.podcert.ate.dev/trust-bundle.pem",
						} {
							if tc.tool == "kubectl" && strings.HasPrefix(required, "--injector-identity=") {
								continue
							}
							if !strings.Contains(args, required) {
								t.Errorf("provider missing %s", required)
							}
						}
						if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil ||
							container.ReadinessProbe.HTTPGet.Port.StrVal != "health" || container.ReadinessProbe.HTTPGet.Path != "/readyz" {
							t.Fatal("missing dedicated readiness probe")
						}
						if !slices.ContainsFunc(container.Ports, func(port corev1.ContainerPort) bool {
							return port.Name == "health" && port.ContainerPort == 9091
						}) {
							t.Fatal("missing health listener port")
						}
					}
				case "Service":
					if doc.Metadata.Name != tc.prefix+"k8s-credential-provider" {
						continue
					}
					for _, port := range doc.Spec.Ports {
						if port.Port == 50051 && port.TargetPort.StrVal == "grpc" {
							portFound = true
						}
					}
				case "ConfigMap":
					if !strings.HasPrefix(doc.Metadata.Name, tc.prefix+"k8s-credential-provider-namespace-policy") {
						continue
					}
					policyFound = true
					var policy namespacePolicyFile
					if err := yaml.UnmarshalStrict([]byte(doc.Data["namespace-policy.yaml"]), &policy); err != nil {
						t.Fatal(err)
					}
					auth, err := newNamespaceAuthorizer(policy)
					if err != nil {
						t.Fatal(err)
					}
					if auth.Allowed("team-a", "ns1") != (tc.name == "custom release") {
						t.Fatal("unexpected namespace policy")
					}
				case "ClusterRole":
					if doc.Metadata.Name != tc.prefix+"k8s-credential-provider-secret-reader" {
						continue
					}
					roleFound = true
					want := []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}}
					if !reflect.DeepEqual(doc.Rules, want) {
						t.Fatalf("provider rules = %#v, want get-only Secret access", doc.Rules)
					}
				case "ClusterRoleBinding":
					if doc.Metadata.Name != tc.prefix+"k8s-credential-provider-secret-reader" {
						continue
					}
					bindingFound = true
					wantRef := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: tc.prefix + "k8s-credential-provider-secret-reader"}
					wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: tc.prefix + "k8s-credential-provider", Namespace: tc.namespace}}
					if doc.RoleRef != wantRef || !reflect.DeepEqual(doc.Subjects, wantSubjects) {
						t.Fatalf("unexpected provider binding: roleRef=%+v subjects=%+v", doc.RoleRef, doc.Subjects)
					}
				}
			}
			if !providerFound || !portFound || !policyFound || !accountFound {
				t.Fatalf("provider=%v port=%v policy=%v account=%v", providerFound, portFound, policyFound, accountFound)
			}
			if !networkPolicyFound {
				t.Error("missing provider network policy")
			}
			if !roleFound || !bindingFound {
				t.Fatalf("role=%v binding=%v", roleFound, bindingFound)
			}
		})
	}
}

func TestHelmAgentgatewayCredentialConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, tool, host, roots string
		args                    []string
	}{
		{name: "default", tool: "helm", host: "k8s-credential-provider.ate-system.svc:50051", roots: "/run/servicedns.podcert.ate.dev/trust-bundle.pem",
			args: []string{"template", "substrate", "../../../kagent-charts/substrate", "-n", "ate-system"}},
		{name: "custom release", tool: "helm", host: "test-k8s-credential-provider.custom.svc:50051", roots: "/run/servicedns.podcert.ate.dev/trust-bundle.pem",
			args: []string{"template", "test", "../../../kagent-charts/substrate", "-n", "custom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := exec.LookPath(tc.tool); err != nil {
				t.Skipf("%s is not installed", tc.tool)
			}
			data, err := exec.CommandContext(t.Context(), tc.tool, tc.args...).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v\n%s", err, data)
			}
			decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
			providers, routes := map[string]int{}, map[string]int{}
			mitmMounts, mitmVolumes, passthroughListeners := 0, 0, 0
			for {
				var doc struct {
					Kind string
					Data map[string]string
					Spec struct{ Template corev1.PodTemplateSpec }
				}
				if err := decoder.Decode(&doc); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if doc.Kind == "Deployment" {
					for _, volume := range doc.Spec.Template.Spec.Volumes {
						if volume.Secret != nil && volume.Secret.SecretName == "egress-mitm-ca-pool" {
							mitmVolumes++
						}
					}
					for _, container := range doc.Spec.Template.Spec.Containers {
						if container.Name != "agentgateway" {
							continue
						}
						for _, mount := range container.VolumeMounts {
							if mount.MountPath == "/run/egress-mitm" {
								mitmMounts++
							}
						}
					}
				}
				if doc.Kind != "ConfigMap" {
					continue
				}
				var config struct {
					Binds []struct {
						Listeners []struct {
							Protocol string
							TLS      struct{ Mode, Cert, Key string }
							Routes   []struct {
								Hostnames []string
								Backends  []struct {
									Dynamic  map[string]any
									Policies struct{ BackendTLS map[string]any }
								}
								Policies struct {
									SubstrateEgress struct {
										Host                string
										CredentialProviders []struct {
											URIAuthority string `json:"uriAuthority"`
											Target       struct {
												Host     string
												Policies struct {
													BackendTLS struct{ Cert, Key, Root string }
												}
											}
										}
									}
								}
							}
						}
					}
				}
				if err := yaml.Unmarshal([]byte(doc.Data["config.yaml"]), &config); err != nil {
					t.Fatal(err)
				}
				for _, bind := range config.Binds {
					for _, listener := range bind.Listeners {
						if listener.Protocol == "TLS" {
							passthroughListeners++
						}
						for _, route := range listener.Routes {
							if route.Policies.SubstrateEgress.Host != "" {
								routes[listener.Protocol]++
							}
							for _, provider := range route.Policies.SubstrateEgress.CredentialProviders {
								providers[listener.Protocol]++
								if listener.Protocol == "HTTPS" {
									if listener.TLS.Mode != "dynamicCa" || listener.TLS.Cert != "/run/egress-mitm/tls.crt" || listener.TLS.Key != "/run/egress-mitm/tls.key" {
										t.Fatal("incorrect MITM configuration")
									}
									// Routes for servicedns origins match a hostname and
									// trust the servicedns bundle. Every other route
									// keeps the public roots.
									wantRoot := "/etc/ssl/certs/ca-certificates.crt"
									if len(route.Hostnames) > 0 {
										wantRoot = tc.roots
									}
									if len(route.Backends) != 1 || route.Backends[0].Dynamic == nil || len(route.Backends[0].Dynamic) != 0 || route.Backends[0].Policies.BackendTLS["root"] != wantRoot {
										t.Fatalf("HTTPS route with hostnames %v must use a dynamic destination with root %s", route.Hostnames, wantRoot)
									}
								} else if listener.Protocol != "HTTP" {
									t.Fatalf("credentials enabled on unexpected protocol %q", listener.Protocol)
								}
								if provider.URIAuthority != "k8s.io" || provider.Target.Host != tc.host {
									t.Fatalf("incorrect provider: %+v", provider)
								}
								tls := provider.Target.Policies.BackendTLS
								if tls.Root != tc.roots || tls.Cert != "/run/podidentity.podcert.ate.dev/credential-bundle.pem" || tls.Key != tls.Cert {
									t.Fatalf("incorrect provider mTLS: %+v", tls)
								}
							}
						}
					}
				}
			}
			if routes["HTTP"] == 0 || routes["HTTPS"] == 0 || providers["HTTP"] != routes["HTTP"] || providers["HTTPS"] != routes["HTTPS"] {
				t.Fatalf("providers=%v, want one per HTTP/HTTPS egress route (routes=%v)", providers, routes)
			}
			if mitmMounts != 1 || mitmVolumes != 1 || passthroughListeners != 1 {
				t.Fatalf("MITM mounts=%d volumes=%d passthrough listeners=%d", mitmMounts, mitmVolumes, passthroughListeners)
			}
		})
	}
}
