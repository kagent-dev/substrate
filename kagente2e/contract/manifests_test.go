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
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"go.ate.dev/substrate/kagente2e/forktest"
)

// podCertificateFiles hold the marked podCertificate projections. Each must
// still have at least one, so a manifest that stops parsing as expected can't
// pass by having nothing to check.
var podCertificateFiles = []string{
	"ate-install/ate-api-server.yaml",
	"ate-install/ate-controller.yaml",
	"ate-install/ate-idp-server.yaml",
	"ate-install/atelet.yaml",
	"ate-install/atenet-egress.yaml",
	"ate-install/atenet-router.yaml",
	"ate-install/components/fake-data-plane/fake-workersync.yaml",
	"ate-install/components/fake-data-plane/kustomization.yaml",
	"ate-install/postgres/postgres.yaml",
	"egress-credential-injection/k8s-credential-provider.yaml",
}

// TestManifestPodCertificatesP384 covers the Kagent keyType blocks in the
// podCertificate projections under manifests/.
//
//	Scenario: every pod certificate requests a P-384 key
//	  Given the manifests under manifests/, including YAML held in strings
//	  When each podCertificate projection is read
//	  Then it sets keyType ECDSAP384
//	  And each file in podCertificateFiles has at least one projection
func TestManifestPodCertificatesP384(t *testing.T) {
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	manifestsDir := filepath.Join(root, "manifests")
	found := map[string]int{}
	err = filepath.WalkDir(manifestsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(manifestsDir, path)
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
		t.Fatalf("walking %s: %v", manifestsDir, err)
	}
	for _, f := range podCertificateFiles {
		if found[f] == 0 {
			t.Errorf("%s: no podCertificate projection found", f)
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
