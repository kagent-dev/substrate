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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"go.ate.dev/substrate/internal/atunnel/egress"
	"go.ate.dev/substrate/internal/installdefaults"
	"go.ate.dev/substrate/internal/proto/ateletpb"
	"go.ate.dev/substrate/internal/substratex509"
)

// TestEgressBrokerActorKeyP384 covers the Kagent block in
// internal/atunnel/egress/credential.go.
//
//	Scenario: atunnel asks the credential broker for a P-384 actor certificate
//	  Given a broker certificate source talking to a stub credential broker
//	  When it mints an actor certificate
//	  Then the CSR it sends carries a P-384 public key
func TestEgressBrokerActorKeyP384(t *testing.T) {
	ca := newBrokerTestCA(t)
	node := "node-a"
	workerCert := ca.issue(t, "spiffe://cluster.local/ns/ate-demo/sa/worker", x509.ExtKeyUsageClientAuth, &substratex509.PodIdentity{
		Namespace: "ate-demo", ServiceAccountName: "worker", ServiceAccountUID: "worker-sa-uid",
		PodName: "worker", PodUID: "worker-uid", NodeName: node, NodeUID: "node-uid",
	})
	ateletCert := ca.issue(t, installdefaults.AteletSPIFFEID(installdefaults.SystemNamespace), x509.ExtKeyUsageServerAuth, &substratex509.PodIdentity{
		Namespace: installdefaults.SystemNamespace, ServiceAccountName: "atelet", ServiceAccountUID: "atelet-sa-uid",
		PodName: "atelet", PodUID: "atelet-uid", NodeName: node, NodeUID: "node-uid",
	})

	dir := t.TempDir()
	credentialPath := filepath.Join(dir, "worker.pem")
	trustPath := filepath.Join(dir, "trust.pem")
	writeBrokerCredentialBundle(t, credentialPath, workerCert)
	if err := os.WriteFile(trustPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	// t.TempDir() embeds the test name, which overruns the unix socket path
	// limit on darwin.
	socketDir, err := os.MkdirTemp("", "broker")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "broker.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(ca.cert)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{ateletCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
	})))
	broker := &stubBroker{ca: ca, keys: make(chan any, 1)}
	ateletpb.RegisterWorkerSupportServer(server, broker)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	source, err := egress.NewBrokerCertificateSource(egress.BrokerConfig{
		SocketPath:           socketPath,
		CredentialBundlePath: credentialPath,
		TrustBundlePath:      trustPath,
		ActorAtespace:        "actor-atespace",
		ActorName:            "actor-name",
		ActorUID:             "actor-uid",
		AteletSPIFFEID:       installdefaults.AteletSPIFFEID(installdefaults.SystemNamespace),
	})
	if err != nil {
		t.Fatalf("NewBrokerCertificateSource() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := source.MintWorkerCertificate(ctx); err != nil {
		t.Fatalf("MintWorkerCertificate() error = %v", err)
	}
	key, ok := (<-broker.keys).(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("CSR public key is not ECDSA")
	}
	if key.Curve != elliptic.P384() {
		t.Errorf("CSR public key curve = %s, want P-384", key.Curve.Params().Name)
	}
}

type stubBroker struct {
	ateletpb.UnimplementedWorkerSupportServer
	ca   *brokerTestCA
	keys chan any
}

func (s *stubBroker) MintActorCertificate(_ context.Context, req *ateletpb.MintActorCertificateRequest) (*ateletpb.MintActorCertificateResponse, error) {
	csr, err := x509.ParseCertificateRequest(req.GetCertificateSigningRequest())
	if err != nil || csr.CheckSignature() != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid CSR")
	}
	select {
	case s.keys <- csr.PublicKey:
	default:
	}
	now := time.Now()
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: "actor"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, s.ca.cert, csr.PublicKey, s.ca.key)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &ateletpb.MintActorCertificateResponse{ActorCertificates: [][]byte{der}}, nil
}

type brokerTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newBrokerTestCA(t *testing.T) *brokerTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          big.NewInt(now.UnixNano()),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}, &x509.Certificate{Subject: pkix.Name{CommonName: "test CA"}}, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &brokerTestCA{cert: cert, key: key}
}

// issue returns a pod certificate for spiffeID carrying identity.
func (ca *brokerTestCA) issue(t *testing.T, spiffeID string, usage x509.ExtKeyUsage, identity *substratex509.PodIdentity) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := url.Parse(spiffeID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		URIs:         []*url.URL{id},
	}
	if err := substratex509.AddPodIdentityToCertificate(identity, template); err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func writeBrokerCredentialBundle(t *testing.T, path string, cert tls.Certificate) {
	t.Helper()
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := os.WriteFile(path, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
}
