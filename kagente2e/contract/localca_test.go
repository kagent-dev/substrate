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
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"

	"go.ate.dev/substrate/internal/localca"
)

// TestLocalCAP384 covers the Kagent blocks in internal/localca/localca.go that
// add KeyTypeECDSAP384, which kubectl-ate install uses for every CA pool.
func TestLocalCAP384(t *testing.T) {
	// Given a CA generated with KeyTypeECDSAP384
	// When the pool holding it is serialized and loaded again
	// Then the root key is ECDSA P-384 and the root certificate carries it.
	t.Run("root key is P-384 after a marshal round trip", func(t *testing.T) {
		pool := p384Pool(t)
		ca := pool.CAs[0]
		key, ok := ca.SigningKey.(*ecdsa.PrivateKey)
		if !ok {
			t.Fatalf("signing key is %T, want *ecdsa.PrivateKey", ca.SigningKey)
		}
		if key.Curve != elliptic.P384() {
			t.Fatalf("signing key curve is %s, want P-384", key.Curve.Params().Name)
		}
		if ca.RootCertificate.PublicKeyAlgorithm != x509.ECDSA {
			t.Fatalf("root certificate key algorithm is %v, want ECDSA", ca.RootCertificate.PublicKeyAlgorithm)
		}
		if pub := ca.RootCertificate.PublicKey.(*ecdsa.PublicKey); pub.Curve != elliptic.P384() {
			t.Fatalf("root certificate curve is %s, want P-384", pub.Curve.Params().Name)
		}
	})

	// Given a P-384 CA pool
	// When it signs a P-384 leaf
	// Then the leaf verifies against the pool's trust anchors.
	t.Run("P-384 pool signs a leaf that verifies", func(t *testing.T) {
		pool := p384Pool(t)
		leafKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		chain, err := pool.CreateCertificate(&x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "leaf"},
			NotBefore:    time.Now().Add(-time.Minute),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}, &leafKey.PublicKey)
		if err != nil {
			t.Fatalf("CreateCertificate: %v", err)
		}
		leaf, err := x509.ParseCertificate(chain[0])
		if err != nil {
			t.Fatal(err)
		}
		anchors, err := pool.TrustAnchors()
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		for _, a := range anchors {
			roots.AddCert(a)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			t.Fatalf("leaf does not verify against the P-384 root: %v", err)
		}
	})

	// Given a P-384 CA
	// When its key and certificate are exported as PEM for a TLS server
	// Then they load as a TLS key pair with a P-384 key.
	t.Run("P-384 CA exports TLS PEM", func(t *testing.T) {
		ca := p384Pool(t).CAs[0]
		keyPEM, err := ca.TLSPrivateKeyPEM()
		if err != nil {
			t.Fatal(err)
		}
		certPEM, err := ca.TLSCertificateChainPEM()
		if err != nil {
			t.Fatal(err)
		}
		// X509KeyPair accepts any PEM key encoding and checks that the key
		// matches the certificate.
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatalf("loading the exported key pair: %v", err)
		}
		key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
		if !ok {
			t.Fatalf("exported key is %T, want ECDSA P-384", pair.PrivateKey)
		}
		if key.Curve != elliptic.P384() {
			t.Fatalf("exported key curve is %s, want P-384", key.Curve.Params().Name)
		}
	})
}

func p384Pool(t *testing.T) *localca.ConcretePool {
	t.Helper()
	ca, err := localca.GenerateCA("kagent-contract", localca.KeyTypeECDSAP384, time.Hour)
	if err != nil {
		t.Fatalf("GenerateCA(KeyTypeECDSAP384): %v", err)
	}
	wire, err := localca.Marshal(&localca.ConcretePool{CAs: []*localca.CA{ca}, ActiveForSigning: ca.ID})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	pool, err := localca.Unmarshal(wire)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	// Each subtest relies on a P-384 issuer, so a focused run still fails
	// when KeyTypeECDSAP384 stops producing one.
	pub, ok := pool.CAs[0].RootCertificate.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("GenerateCA(KeyTypeECDSAP384) root key is %T, want ECDSA P-384", pool.CAs[0].RootCertificate.PublicKey)
	}
	if pub.Curve != elliptic.P384() {
		t.Fatalf("GenerateCA(KeyTypeECDSAP384) root curve is %s, want P-384", pub.Curve.Params().Name)
	}
	return pool
}
