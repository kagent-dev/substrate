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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.ate.dev/substrate/internal/credbundle"
)

// TestCredBundleECKeys covers the Kagent blocks in
// internal/credbundle/credbundle.go that accept SEC 1 "EC PRIVATE KEY" blocks
// as well as PKCS#8, so bundles written by tools that emit SEC 1 load.
func TestCredBundleECKeys(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certDER := selfSigned(t, key)

	sec1, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		blockType string
		der       []byte
	}{
		// Given a credential bundle with an "EC PRIVATE KEY" P-384 key and its certificate
		// When credbundle.Parse loads it
		// Then it returns the P-384 key paired with the certificate.
		{"SEC 1 EC PRIVATE KEY loads", "EC PRIVATE KEY", sec1},
		// Given a credential bundle with a PKCS#8 "PRIVATE KEY" P-384 key
		// When credbundle.Parse loads it
		// Then it still loads, so the Kagent change kept upstream's format.
		{"PKCS#8 PRIVATE KEY still loads", "PRIVATE KEY", pkcs8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bundle.pem")
			bundle := append(
				pem.EncodeToMemory(&pem.Block{Type: tc.blockType, Bytes: tc.der}),
				pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})...)
			if err := os.WriteFile(path, bundle, 0o600); err != nil {
				t.Fatal(err)
			}
			cert, err := credbundle.Parse(path)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
			if !ok {
				t.Fatalf("private key is %T, want *ecdsa.PrivateKey", cert.PrivateKey)
			}
			if !got.Equal(key) {
				t.Fatal("parsed key differs from the written key")
			}
			if !got.PublicKey.Equal(cert.Leaf.PublicKey) {
				t.Fatal("parsed key does not match the leaf certificate")
			}
		})
	}
}

func selfSigned(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "bundle"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}
