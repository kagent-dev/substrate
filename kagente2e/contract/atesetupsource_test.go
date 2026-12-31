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
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"

	"go.ate.dev/substrate/kagente2e/forktest"
)

// TestAteSetupPodCertificatesP384 covers the Kagent keyType blocks in the
// manifests ate-setup holds in its Go source, such as the CSI driver patch in
// cmd/ate-setup/internal/steps/csi.go. Applying them needs a cluster node, so
// the test reads the source instead.
//
//	Scenario: every pod certificate ate-setup applies requests a P-384 key
//	  Given the string constants in cmd/ate-setup/internal/steps
//	  When each podCertificate projection in them is read as YAML
//	  Then it sets keyType ECDSAP384
//	  And at least one projection is found
func TestAteSetupPodCertificatesP384(t *testing.T) {
	root, err := forktest.RepoRoot()
	if err != nil {
		t.Fatalf("finding the repository root: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(root, "cmd", "ate-setup", "internal", "steps", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := 0
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			expr, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			s, ok := stringExpr(expr)
			if !ok {
				return true
			}
			for _, pc := range podCertificates(s) {
				found++
				if got := pc["keyType"]; got != "ECDSAP384" {
					t.Errorf("%s: podCertificate for signer %v has keyType %v, want ECDSAP384", fset.Position(expr.Pos()), pc["signerName"], got)
				}
			}
			return false
		})
	}
	if found == 0 {
		t.Error("no podCertificate projection found in cmd/ate-setup/internal/steps")
	}
}

// stringExpr returns the value of a string literal, or of a concatenation of
// string literals and other operands, with each other operand read as
// "placeholder" so the result still parses as YAML.
func stringExpr(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, xok := stringExpr(e.X)
		y, yok := stringExpr(e.Y)
		if !xok && !yok {
			return "", false
		}
		if !xok {
			x = "placeholder"
		}
		if !yok {
			y = "placeholder"
		}
		return x + y, true
	case *ast.ParenExpr:
		return stringExpr(e.X)
	}
	return "", false
}
