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

	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	certsv1 "k8s.io/api/certificates/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"go.ate.dev/substrate/internal/localca"
	"go.ate.dev/substrate/internal/podidentity"
)

// TestPodIdentityP384 covers the Kagent block in
// internal/podidentity/podidentity.go that makes RequestCertificate generate
// a P-384 key. The e2e RouterClient and kubectl-ate use it to get the client
// certificate the ingress router verifies.
func TestPodIdentityP384(t *testing.T) {
	// Given a cluster serving certificates.k8s.io/v1 PodCertificateRequests
	// And a podidentity signer that issues whatever key the stub CSR carries
	// When RequestCertificate asks for a certificate
	// Then the stub CSR carries a P-384 key and the returned certificate pairs
	// that P-384 key with the issued leaf.
	t.Run("requests a certificate for a P-384 key", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()

		cs := fake.NewClientset()
		cs.Resources = []*metav1.APIResourceList{{
			GroupVersion: certsv1.SchemeGroupVersion.String(),
			APIResources: []metav1.APIResource{{Name: "podcertificaterequests", Namespaced: true, Kind: "PodCertificateRequest"}},
		}}
		var seq atomic.Int64
		cs.PrependReactor("create", "podcertificaterequests", func(action k8stesting.Action) (bool, runtime.Object, error) {
			pcr := action.(k8stesting.CreateAction).GetObject().(*certsv1.PodCertificateRequest)
			if pcr.Name == "" {
				pcr.Name = fmt.Sprintf("%s%d", pcr.GenerateName, seq.Add(1))
			}
			return false, nil, nil
		})

		ca, err := localca.GenerateCA("signer", localca.KeyTypeECDSAP384, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		signer := &localca.ConcretePool{CAs: []*localca.CA{ca}, ActiveForSigning: ca.ID}
		curves := make(chan elliptic.Curve, 1)
		go issueAll(ctx, t, cs, "ns", signer, curves)

		cert, err := podidentity.RequestCertificate(ctx, cs, "kagent-contract", "ns", "sa", 20*time.Second)
		if err != nil {
			t.Fatalf("RequestCertificate: %v", err)
		}
		if curve := <-curves; curve != elliptic.P384() {
			t.Fatalf("stub CSR key curve is %s, want P-384", curve.Params().Name)
		}
		key, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
		if !ok {
			t.Fatalf("private key is %T, want *ecdsa.PrivateKey", cert.PrivateKey)
		}
		if key.Curve != elliptic.P384() {
			t.Fatalf("private key curve is %s, want P-384", key.Curve.Params().Name)
		}
		if !key.PublicKey.Equal(leafPublicKey(t, &cert)) {
			t.Fatal("private key does not match the issued leaf")
		}
	})
}

// issueAll plays the podidentity signer: it issues every pending request in
// namespace for the key in its stub CSR and reports that key's curve.
func issueAll(ctx context.Context, t *testing.T, cs *fake.Clientset, namespace string, signer *localca.ConcretePool, curves chan<- elliptic.Curve) {
	pcrs := cs.CertificatesV1().PodCertificateRequests(namespace)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
		list, err := pcrs.List(ctx, metav1.ListOptions{})
		if err != nil {
			continue
		}
		for i := range list.Items {
			pcr := &list.Items[i]
			if len(pcr.Status.Conditions) > 0 {
				continue
			}
			csr, err := x509.ParseCertificateRequest(pcr.Spec.StubPKCS10Request)
			if err != nil {
				t.Errorf("parsing stub CSR: %v", err)
				return
			}
			pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
			if !ok {
				t.Errorf("stub CSR key is %T, want *ecdsa.PublicKey", csr.PublicKey)
				return
			}
			select {
			case curves <- pub.Curve:
			default:
			}
			chain, err := signer.CreateCertificate(&x509.Certificate{
				SerialNumber: big.NewInt(1),
				Subject:      pkix.Name{CommonName: pcr.Spec.ServiceAccountName},
				NotBefore:    time.Now().Add(-time.Minute),
				NotAfter:     time.Now().Add(time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}, pub)
			if err != nil {
				t.Errorf("issuing: %v", err)
				return
			}
			var chainPEM []byte
			for _, der := range chain {
				chainPEM = append(chainPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
			}
			pcr.Status.CertificateChain = string(chainPEM)
			pcr.Status.Conditions = []metav1.Condition{{
				Type:               certsv1.PodCertificateRequestConditionTypeIssued,
				Status:             metav1.ConditionTrue,
				Reason:             "Issued",
				LastTransitionTime: metav1.Now(),
			}}
			if _, err := pcrs.UpdateStatus(ctx, pcr, metav1.UpdateOptions{}); err != nil {
				t.Errorf("updating status: %v", err)
				return
			}
		}
	}
}
