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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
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
// internal/credbundle/credbundle.go that accept SEC 1 "EC PRIVATE KEY" and
// PKCS#1 "RSA PRIVATE KEY" blocks as well as PKCS#8, so bundles written by
// tools that emit those formats load. The PKCS#8 case is upstream behavior,
// kept as a control that the Kagent blocks didn't break it.
func TestCredBundleECKeys(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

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
		key       crypto.Signer
	}{
		// Given a credential bundle with an "EC PRIVATE KEY" P-384 key and its certificate
		// When credbundle.Parse loads it
		// Then it returns the P-384 key paired with the certificate.
		{"SEC 1 EC PRIVATE KEY loads", "EC PRIVATE KEY", sec1, key},
		// Given a credential bundle with a PKCS#8 "PRIVATE KEY" P-384 key
		// When credbundle.Parse loads it
		// Then it still loads, so the Kagent change kept upstream's format.
		{"PKCS#8 PRIVATE KEY still loads", "PRIVATE KEY", pkcs8, key},
		// Given a credential bundle with a PKCS#1 "RSA PRIVATE KEY" and its certificate
		// When credbundle.Parse loads it
		// Then it returns the RSA key paired with the certificate.
		{"PKCS#1 RSA PRIVATE KEY loads", "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey), rsaKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bundle.pem")
			bundle := append(
				pem.EncodeToMemory(&pem.Block{Type: tc.blockType, Bytes: tc.der}),
				pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: selfSigned(t, tc.key)})...)
			if err := os.WriteFile(path, bundle, 0o600); err != nil {
				t.Fatal(err)
			}
			cert, err := credbundle.Parse(path)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got, ok := cert.PrivateKey.(crypto.Signer)
			if !ok {
				t.Fatalf("private key is %T, want a crypto.Signer", cert.PrivateKey)
			}
			if !got.(interface{ Equal(crypto.PrivateKey) bool }).Equal(tc.key) {
				t.Fatal("parsed key differs from the written key")
			}
			if !got.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(leafPublicKey(t, cert)) {
				t.Fatal("parsed key does not match the leaf certificate")
			}
		})
	}
}

// leafPublicKey parses the first certificate of the chain rather than
// relying on the optional Leaf field.
func leafPublicKey(t *testing.T, cert *tls.Certificate) crypto.PublicKey {
	t.Helper()
	if len(cert.Certificate) == 0 {
		t.Fatal("certificate chain is empty")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parsing the leaf certificate: %v", err)
	}
	return leaf.PublicKey
}

func selfSigned(t *testing.T, key crypto.Signer) []byte {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "bundle"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}
