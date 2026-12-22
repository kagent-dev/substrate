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

// TestManifestPodCertificatesP384 covers the Kagent keyType blocks in the
// podCertificate projections under manifests/, in the CSI hostpath driver
// that ate-setup applies, and in the egressauthz suite's egressprobe Pod.
//
//	Scenario: every pod certificate requests a P-384 key
//	  Given the YAML under podCertificateDirs, including YAML held in strings
//	  When each podCertificate projection is read
//	  Then it sets keyType ECDSAP384
//	  And each entry in podCertificateDirs has at least one projection
//
// Files are discovered rather than listed, so an upstream rename or a new
// manifest is checked without editing this test.
func TestManifestPodCertificatesP384(t *testing.T) {
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	for _, dir := range podCertificateDirs {
		if walkPodCertificates(t, root, dir) == 0 {
			t.Errorf("%s: no podCertificate projection found", dir)
		}
	}
}

// walkPodCertificates checks every podCertificate projection in the YAML
// under root/dir and returns how many it found.
func walkPodCertificates(t *testing.T, root, dir string) int {
	t.Helper()
	found := 0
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
				found++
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
	return found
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
//	  Given every route under manifests/ with a substrateIngress policy
//	  When its directResponse conditions are read
//	  Then it answers 404 when ate-target-actor repeats in the CONNECT headers
//	  Or when it repeats in the request headers
//	  And there is at least one such route
//
// Routes are found by their policy, not by file or ConfigMap name. The
// condition is compared whole, ignoring whitespace: a weakened operator or a
// dropped presence check changes which requests are refused.
func TestAgentgatewayRejectsDuplicateActorHeader(t *testing.T) {
	want := strings.Join(strings.Fields(`
		('ate-target-actor' in source.connectHeaders &&
		 size(source.connectHeaders.raw()['ate-target-actor']) != 1) ||
		('ate-target-actor' in request.headers &&
		 size(request.headers.raw()['ate-target-actor']) != 1)`), "")
	routes := manifestNodes(t, func(m map[string]any) bool {
		_, ok := child(m, "policies")["substrateIngress"]
		return ok
	})
	if len(routes) == 0 {
		t.Fatal("manifests/ has no route with a substrateIngress policy")
	}
	for _, r := range routes {
		rejected := false
		for _, c := range list(child(child(r.node, "policies"), "directResponse"), "conditional") {
			if c["status"] == float64(404) && strings.Join(strings.Fields(str(c, "condition")), "") == want {
				rejected = true
			}
		}
		if !rejected {
			t.Errorf("%s: route %q has no 404 directResponse with condition %s", r.rel, str(r.node, "name"), want)
		}
	}
}

// TestAgentgatewayEgressCurveP384 covers the Kagent ECC_CURVE block in the
// agentgateway component.
//
//	Scenario: egress agentgateway mints P-384 leaves
//	  Given every ECC_CURVE environment variable under manifests/
//	  Then each is set to P384
//	  And there is at least one
func TestAgentgatewayEgressCurveP384(t *testing.T) {
	envs := manifestNodes(t, func(m map[string]any) bool {
		_, ok := m["value"]
		return m["name"] == "ECC_CURVE" && ok
	})
	if len(envs) == 0 {
		t.Fatal("manifests/ sets no ECC_CURVE")
	}
	for _, e := range envs {
		if got := str(e.node, "value"); got != "P384" {
			t.Errorf("%s: ECC_CURVE = %q, want P384", e.rel, got)
		}
	}
}

// TestPostgresPostQuantumKeyExchange covers the Kagent ssl_groups blocks in
// the postgresql.conf values.
//
//	Scenario: Postgres offers hybrid post-quantum key exchange first
//	  Given every postgresql.conf under manifests/, including merge patches
//	  When ssl_groups is read
//	  Then its first preference tier includes X25519MLKEM768
//	  And there is at least one postgresql.conf
func TestPostgresPostQuantumKeyExchange(t *testing.T) {
	confs := manifestNodes(t, func(m map[string]any) bool {
		_, ok := m["postgresql.conf"].(string)
		return ok
	})
	if len(confs) == 0 {
		t.Fatal("manifests/ has no postgresql.conf")
	}
	for _, c := range confs {
		groups, ok := postgresSetting(str(c.node, "postgresql.conf"), "ssl_groups")
		if !ok {
			t.Errorf("%s: postgresql.conf does not set ssl_groups", c.rel)
			continue
		}
		firstTier, _, _ := strings.Cut(groups, "/")
		if !slices.Contains(strings.Split(strings.ReplaceAll(firstTier, " ", ""), ":"), "X25519MLKEM768") {
			t.Errorf("%s: ssl_groups = %q, want X25519MLKEM768 in the first tier", c.rel, groups)
		}
	}
}

// TestEgressUpstreamTLS13 covers the Kagent tls_params blocks in the egress
// Envoy config.
//
//	Scenario: egress reaches origins over TLS 1.3
//	  Given every Envoy cluster under manifests/ whose transport_socket is an
//	    UpstreamTlsContext
//	  Then that context's maximum TLS version is TLSv1_3
//	  And there is at least one
//
// Clusters are found by their transport socket, not by cluster or ConfigMap
// name, so an upstream rename or a new TLS cluster is still checked. Sockets
// under transport_socket_matches are upstream's and are not checked.
func TestEgressUpstreamTLS13(t *testing.T) {
	upstreamTLS := func(m map[string]any) map[string]any {
		return child(child(m, "transport_socket"), "typed_config")
	}
	contexts := manifestNodes(t, func(m map[string]any) bool {
		return strings.HasSuffix(str(upstreamTLS(m), "@type"), ".UpstreamTlsContext")
	})
	if len(contexts) == 0 {
		t.Fatal("manifests/ has no cluster with an UpstreamTlsContext transport socket")
	}
	for _, c := range contexts {
		if got := str(child(child(upstreamTLS(c.node), "common_tls_context"), "tls_params"), "tls_maximum_protocol_version"); got != "TLSv1_3" {
			t.Errorf("%s: cluster %q allows upstream TLS up to %q, want TLSv1_3", c.rel, str(c.node, "name"), got)
		}
	}
}

// manifestNode is a YAML mapping found under manifests/.
type manifestNode struct {
	rel  string
	node map[string]any
}

// manifestNodes returns every mapping under manifests/ that match accepts.
// It also reads YAML embedded in multi-line strings, such as ConfigMap data
// and kustomize patches.
func manifestNodes(t *testing.T, match func(map[string]any) bool) []manifestNode {
	t.Helper()
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	var out []manifestNode
	var walk func(rel string, v any)
	walk = func(rel string, v any) {
		switch v := v.(type) {
		case map[string]any:
			if match(v) {
				out = append(out, manifestNode{rel, v})
			}
			for _, c := range v {
				walk(rel, c)
			}
		case []any:
			for _, c := range v {
				walk(rel, c)
			}
		case string:
			if strings.Contains(v, "\n") {
				for _, doc := range strings.Split(v, "\n---") {
					var inner any
					if yaml.Unmarshal([]byte(doc), &inner) == nil {
						switch inner.(type) {
						case map[string]any, []any:
							walk(rel, inner)
						}
					}
				}
			}
		}
	}
	dir := filepath.Join(root, "manifests")
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, doc := range bytes.Split(data, []byte("\n---")) {
			var v any
			if err := yaml.Unmarshal(doc, &v); err != nil {
				t.Fatalf("%s: parsing YAML: %v", rel, err)
			}
			walk(rel, v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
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
