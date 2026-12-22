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

package contract

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"go.ate.dev/substrate/kagente2e/forktest"
)

// podCertificateDirs holds the YAML that installs and E2E suites apply:
// manifests/, the CSI hostpath driver that ate-setup's setupCSIHostpath
// builds and applies, and the egressauthz suite's egressprobe Pod. A file
// named here is read whatever its extension.
var podCertificateDirs = []string{
	"manifests",
	"hack/third_party/csi-driver-host-path/deploy",
	"internal/e2e/fixtures/testserver/egressprobe.yaml.tmpl",
}

// podCertificateFiles hold the marked podCertificate projections. Each must
// still have at least one, so a manifest that stops parsing as expected can't
// pass by having nothing to check.
var podCertificateFiles = []string{
	"manifests/ate-install/ate-api-server.yaml",
	"manifests/ate-install/ate-controller.yaml",
	"manifests/ate-install/ate-idp-server.yaml",
	"manifests/ate-install/atelet.yaml",
	"manifests/ate-install/atenet-egress.yaml",
	"manifests/ate-install/atenet-router.yaml",
	"manifests/ate-install/components/fake-data-plane/fake-workersync.yaml",
	"manifests/ate-install/components/fake-data-plane/kustomization.yaml",
	"manifests/ate-install/postgres/postgres.yaml",
	"manifests/egress-credential-injection/k8s-credential-provider.yaml",
	"hack/third_party/csi-driver-host-path/deploy/csi-hostpath-testing.yaml",
	"internal/e2e/fixtures/testserver/egressprobe.yaml.tmpl",
}

// TestManifestPodCertificatesP384 covers the Kagent keyType blocks in the
// podCertificate projections under manifests/, in the CSI hostpath driver
// that ate-setup applies, and in the egressauthz suite's egressprobe Pod.
//
//	Scenario: every pod certificate requests a P-384 key
//	  Given the YAML under podCertificateDirs, including YAML held in strings
//	  When each podCertificate projection is read
//	  Then it sets keyType ECDSAP384
//	  And each file in podCertificateFiles has at least one projection
func TestManifestPodCertificatesP384(t *testing.T) {
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	found := map[string]int{}
	for _, dir := range podCertificateDirs {
		walkPodCertificates(t, root, dir, found)
	}
	for _, f := range podCertificateFiles {
		if found[f] == 0 {
			t.Errorf("%s: no podCertificate projection found", f)
		}
	}
}

// walkPodCertificates checks every podCertificate projection in the YAML
// under root/dir and counts them in found by repository-relative path.
func walkPodCertificates(t *testing.T, root, dir string, found map[string]int) {
	t.Helper()
	start := filepath.Join(root, dir)
	err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (path != start && !strings.HasSuffix(path, ".yaml")) {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, doc := range bytes.Split(data, []byte("\n---")) {
			var v any
			if err := yaml.Unmarshal(doc, &v); err != nil {
				t.Errorf("%s: parsing YAML: %v", rel, err)
				continue
			}
			for _, pc := range podCertificates(v) {
				found[rel]++
				if got := pc["keyType"]; got != "ECDSAP384" {
					t.Errorf("%s: podCertificate for signer %v has keyType %v, want ECDSAP384", rel, pc["signerName"], got)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
}

// podCertificateScripts are shell scripts that apply podCertificate
// projections from heredocs or kubectl patch strings.
var podCertificateScripts = []string{
	"hack/setup-csi-nfs-kind.sh",
}

// scriptYAML matches a heredoc body or a single-quoted kubectl patch.
var scriptYAML = regexp.MustCompile(`(?s)<<'?EOF'?\n(.*?)\nEOF\n|--patch '(.*?)'`)

// TestScriptPodCertificatesP384 covers the Kagent keyType blocks in the
// podCertificate projections that development scripts apply.
//
//	Scenario: every pod certificate a script applies requests a P-384 key
//	  Given each script in podCertificateScripts
//	  When the YAML in its heredocs and kubectl patch strings is read
//	  Then each podCertificate projection sets keyType ECDSAP384
//	  And each script has at least one projection
func TestScriptPodCertificatesP384(t *testing.T) {
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	for _, script := range podCertificateScripts {
		data, err := os.ReadFile(filepath.Join(root, script))
		if err != nil {
			t.Fatalf("reading %s: %v", script, err)
		}
		found := 0
		for _, m := range scriptYAML.FindAllStringSubmatch(string(data), -1) {
			body := m[1] + m[2]
			for _, doc := range strings.Split(body, "\n---") {
				var v any
				if err := yaml.Unmarshal([]byte(doc), &v); err != nil {
					t.Errorf("%s: parsing embedded YAML: %v", script, err)
					continue
				}
				for _, pc := range podCertificates(v) {
					found++
					if got := pc["keyType"]; got != "ECDSAP384" {
						t.Errorf("%s: podCertificate for signer %v has keyType %v, want ECDSAP384", script, pc["signerName"], got)
					}
				}
			}
		}
		if found == 0 {
			t.Errorf("%s: no podCertificate projection found", script)
		}
	}
}

// podCertificates returns every podCertificate projection in v, including
// those inside string values that hold YAML, such as kustomize patches.
func podCertificates(v any) []map[string]any {
	var out []map[string]any
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if pc, ok := child.(map[string]any); ok && k == "podCertificate" {
				out = append(out, pc)
				continue
			}
			out = append(out, podCertificates(child)...)
		}
	case []any:
		for _, child := range v {
			out = append(out, podCertificates(child)...)
		}
	case string:
		if strings.Contains(v, "podCertificate:") {
			for _, doc := range strings.Split(v, "\n---") {
				var inner any
				if yaml.Unmarshal([]byte(doc), &inner) == nil {
					out = append(out, podCertificates(inner)...)
				}
			}
		}
	}
	return out
}

// TestAgentgatewayRejectsDuplicateActorHeader covers the Kagent
// directResponse blocks in the agentgateway router configs.
//
//	Scenario: a request naming more than one target actor is refused
//	  Given each agentgateway router config under manifests/
//	  When the routes that serve actors are read
//	  Then each answers 404 when ate-target-actor repeats in the CONNECT headers
//	  Or when it repeats in the request headers
//
// The condition is compared whole, ignoring whitespace: a weakened operator
// or a dropped presence check changes which requests are refused.
func TestAgentgatewayRejectsDuplicateActorHeader(t *testing.T) {
	want := strings.Join(strings.Fields(`
		('ate-target-actor' in source.connectHeaders &&
		 size(source.connectHeaders.raw()['ate-target-actor']) != 1) ||
		('ate-target-actor' in request.headers &&
		 size(request.headers.raw()['ate-target-actor']) != 1)`), "")
	for _, rel := range []string{
		"ate-install/components/agentgateway/configmap.yaml",
		"ate-install/components/agentgateway-static-mtls/configmap.yaml",
	} {
		t.Run(rel, func(t *testing.T) {
			config := embeddedYAML(t, configMapData(t, rel, "atenet-router-agentgateway-config", "config.yaml"))
			routes := actorRoutes(config)
			if len(routes) == 0 {
				t.Fatal("no route named substrate-actors*")
			}
			for _, route := range routes {
				rejected := false
				for _, c := range list(child(child(route, "policies"), "directResponse"), "conditional") {
					if c["status"] == float64(404) && strings.Join(strings.Fields(str(c, "condition")), "") == want {
						rejected = true
					}
				}
				if !rejected {
					t.Errorf("route %q has no 404 directResponse with condition %s", str(route, "name"), want)
				}
			}
		})
	}
}

// TestAgentgatewayEgressCurveP384 covers the Kagent ECC_CURVE block in the
// agentgateway component.
//
//	Scenario: egress agentgateway mints P-384 leaves
//	  Given the agentgateway kustomize component
//	  When its patch of the atenet-egress Deployment is read
//	  Then the agentgateway container sets ECC_CURVE to P384
func TestAgentgatewayEgressCurveP384(t *testing.T) {
	const rel = "ate-install/components/agentgateway/kustomization.yaml"
	var kustomization map[string]any
	if err := yaml.Unmarshal(readManifest(t, rel), &kustomization); err != nil {
		t.Fatalf("%s: parsing YAML: %v", rel, err)
	}
	var found bool
	for _, p := range list(kustomization, "patches") {
		target := child(p, "target")
		if str(target, "kind") != "Deployment" || str(target, "name") != "atenet-egress" {
			continue
		}
		var patch any
		if err := yaml.Unmarshal([]byte(str(p, "patch")), &patch); err != nil {
			t.Fatalf("%s: parsing the atenet-egress patch: %v", rel, err)
		}
		for _, c := range containersNamed(patch, "agentgateway") {
			found = true
			var curve []string
			for _, e := range list(c, "env") {
				if str(e, "name") == "ECC_CURVE" {
					curve = append(curve, str(e, "value"))
				}
			}
			if len(curve) != 1 || curve[0] != "P384" {
				t.Errorf("agentgateway container sets ECC_CURVE to %q, want exactly P384", curve)
			}
		}
	}
	if !found {
		t.Fatalf("%s: no agentgateway container in a patch of Deployment atenet-egress", rel)
	}
}

// TestPostgresPostQuantumKeyExchange covers the Kagent ssl_groups blocks in
// the postgresql.conf values.
//
//	Scenario: Postgres offers hybrid post-quantum key exchange first
//	  Given each postgresql.conf under manifests/
//	  When ssl_groups is read
//	  Then its first preference tier includes X25519MLKEM768
func TestPostgresPostQuantumKeyExchange(t *testing.T) {
	for _, rel := range []string{
		"ate-install/postgres/postgres.yaml",
		// A merge patch onto postgres-config, so it has no kind or name.
		"ate-install/postgres-size10/postgres-config-patch.yaml",
	} {
		t.Run(rel, func(t *testing.T) {
			groups, ok := postgresSetting(configMapData(t, rel, "postgres-config", "postgresql.conf"), "ssl_groups")
			if !ok {
				t.Fatal("postgresql.conf does not set ssl_groups")
			}
			firstTier, _, _ := strings.Cut(groups, "/")
			if !slices.Contains(strings.Split(strings.ReplaceAll(firstTier, " ", ""), ":"), "X25519MLKEM768") {
				t.Errorf("ssl_groups = %q, want X25519MLKEM768 in the first tier", groups)
			}
		})
	}
}

// TestEgressUpstreamTLS13 covers the Kagent tls_params blocks in the egress
// Envoy config.
//
//	Scenario: egress reaches origins over TLS 1.3
//	  Given the atenet-egress Envoy config
//	  When each cluster that originates TLS to an origin is read
//	  Then its maximum TLS version is TLSv1_3
func TestEgressUpstreamTLS13(t *testing.T) {
	const rel = "ate-install/atenet-egress.yaml"
	envoy := embeddedYAML(t, configMapData(t, rel, "atenet-egress", "envoy.yaml"))
	clusters := map[string]map[string]any{}
	for _, c := range list(child(envoy, "static_resources"), "clusters") {
		clusters[str(c, "name")] = c
	}
	for _, name := range []string{"egress_forward_proxy", "egress_forward_proxy_grpc", "egress_forward_proxy_websocket"} {
		socket := child(child(clusters[name], "transport_socket"), "typed_config")
		if !strings.HasSuffix(str(socket, "@type"), ".UpstreamTlsContext") {
			t.Errorf("cluster %q has no upstream TLS transport socket", name)
			continue
		}
		if got := str(child(child(socket, "common_tls_context"), "tls_params"), "tls_maximum_protocol_version"); got != "TLSv1_3" {
			t.Errorf("cluster %q allows upstream TLS up to %q, want TLSv1_3", name, got)
		}
	}
}

// containersNamed returns the containers named name anywhere in v, so it
// reads both strategic merge and JSON 6902 patches.
func containersNamed(v any, name string) []map[string]any {
	var out []map[string]any
	switch v := v.(type) {
	case map[string]any:
		if v["name"] == name && v["image"] != nil {
			return append(out, v)
		}
		for _, c := range v {
			out = append(out, containersNamed(c, name)...)
		}
	case []any:
		for _, c := range v {
			out = append(out, containersNamed(c, name)...)
		}
	}
	return out
}

// actorRoutes returns the agentgateway routes named substrate-actors*, at the
// top level and inside bind listeners.
func actorRoutes(config map[string]any) []map[string]any {
	var routes []map[string]any
	routes = append(routes, list(config, "routes")...)
	for _, bind := range list(config, "binds") {
		for _, l := range list(bind, "listeners") {
			routes = append(routes, list(l, "routes")...)
		}
	}
	var out []map[string]any
	for _, r := range routes {
		if strings.HasPrefix(str(r, "name"), "substrate-actors") {
			out = append(out, r)
		}
	}
	return out
}

// postgresSetting returns the unquoted value of the last uncommented
// assignment to key in a postgresql.conf.
func postgresSetting(conf, key string) (string, bool) {
	var value string
	var found bool
	for _, line := range strings.Split(conf, "\n") {
		line, _, _ = strings.Cut(line, "#")
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(k) == key {
			value, found = strings.Trim(strings.TrimSpace(v), "'"), true
		}
	}
	return value, found
}

func readManifest(t *testing.T, rel string) []byte {
	t.Helper()
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "manifests", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// configMapData returns data[key] of the ConfigMap named name in rel, or of a
// document in rel with no kind, which is a patch onto that ConfigMap.
func configMapData(t *testing.T, rel, name, key string) string {
	t.Helper()
	for _, doc := range bytes.Split(readManifest(t, rel), []byte("\n---")) {
		var obj map[string]any
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			t.Fatalf("%s: parsing YAML: %v", rel, err)
		}
		kind := str(obj, "kind")
		if kind == "" && child(obj, "data") != nil || kind == "ConfigMap" && str(child(obj, "metadata"), "name") == name {
			if v, ok := child(obj, "data")[key].(string); ok {
				return v
			}
			t.Fatalf("%s: ConfigMap %s has no data key %q", rel, name, key)
		}
	}
	t.Fatalf("%s: no ConfigMap named %s", rel, name)
	return ""
}

func embeddedYAML(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("parsing embedded YAML: %v", err)
	}
	return v
}

func child(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func str(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func list(m map[string]any, key string) []map[string]any {
	var out []map[string]any
	items, _ := m[key].([]any)
	for _, item := range items {
		if v, ok := item.(map[string]any); ok {
			out = append(out, v)
		}
	}
	return out
}
