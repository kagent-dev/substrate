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

// Package identity checks, on a live install, that the identities Substrate
// issues use the key types the Kagent blocks select: P-384 CAs and pod
// certificates, and ES384 actor JWTs.
package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/ateclient"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/internal/localca"
	"go.ate.dev/substrate/internal/localjwtauthority"
	"go.ate.dev/substrate/internal/portforward"
	"go.ate.dev/substrate/internal/resources"
	"go.ate.dev/substrate/kagente2e/internal/testenv"
)

const podCertNamespace = "podcertificate-controller-system"

// TestCAPoolsP384 covers the P-384 CA pools the installer creates
// (pkg/kagent/install) on top of the Kagent P-384 key type in internal/localca.
//
//	Scenario: every installed CA pool is P-384
//	  Given a cluster installed with kubectl ate
//	  When each CA pool Secret is decoded
//	  Then every CA in it has a P-384 root key signed with ECDSA-SHA384
func TestCAPoolsP384(t *testing.T) {
	ctx := t.Context()
	k8s := e2e.GetClients().K8s
	for _, pool := range []struct{ namespace, name string }{
		{podCertNamespace, "service-dns-ca-pool"},
		{podCertNamespace, "pod-identity-ca-pool"},
		{podCertNamespace, "postgres-ca-pool"},
		{e2e.SystemNamespace(), "actor-id-ca-pool"},
		{e2e.SystemNamespace(), "egress-mitm-ca-pool"},
	} {
		t.Run(pool.name, func(t *testing.T) {
			secret, err := k8s.CoreV1().Secrets(pool.namespace).Get(ctx, pool.name, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("reading %s/%s: %v", pool.namespace, pool.name, err)
			}
			decoded, err := localca.Unmarshal(secret.Data["pool"])
			if err != nil {
				t.Fatalf("decoding %s/%s: %v", pool.namespace, pool.name, err)
			}
			if len(decoded.CAs) == 0 {
				t.Fatalf("%s/%s holds no CAs", pool.namespace, pool.name)
			}
			for _, ca := range decoded.CAs {
				requireP384(t, "CA "+ca.ID+" root key", ca.RootCertificate.PublicKey)
				if got := ca.RootCertificate.SignatureAlgorithm; got != x509.ECDSAWithSHA384 {
					t.Errorf("CA %s root is signed with %v, want ECDSA-SHA384", ca.ID, got)
				}
			}
		})
	}
}

// TestActorJWTIssuerES384 covers the ES384 JWT pool and its published keys
// (Kagent blocks in internal/localjwtauthority).
//
//	Scenario: the actor JWT pool signs with ES384
//	  Given a cluster installed with kubectl ate
//	  When the actor-id-jwt-pool Secret is decoded
//	  Then its active authority uses ES384 with a P-384 key
//
//	Scenario: the IdP publishes the active key as a P-384 JWK
//	  Given the ate-idp-server serving the pool
//	  When /openid/v1/jwks is fetched
//	  Then it lists the active key ID as kty EC, crv P-384, alg ES384
func TestActorJWTIssuerES384(t *testing.T) {
	ctx := t.Context()
	activeID := activeJWTAuthority(t, ctx)
	jwks := fetchJWKS(t, ctx)
	key, ok := jwks[activeID]
	if !ok {
		t.Fatalf("IdP JWKS lacks the active key %q; it lists %v", activeID, keyIDs(jwks))
	}
	if key.KeyType != "EC" || key.Curve != "P-384" || key.Algorithm != "ES384" {
		t.Errorf("IdP publishes key %q as kty=%q crv=%q alg=%q, want EC, P-384, ES384", activeID, key.KeyType, key.Curve, key.Algorithm)
	}
}

// TestWorkerIdentity covers identities issued to a running actor's worker.
//
//	Scenario: worker pods request P-384 pod certificates
//	  Given a WorkerPool reconciled by atecontroller
//	  When its worker pods are listed
//	  Then the atunnel identity volume requests keyType ECDSAP384 from the
//	    podidentity signer (cmd/atecontroller workerpool_apply.go)
//
//	Scenario: an injected actor JWT is ES384 and verifies against the IdP
//	  Given a running actor whose egress rule injects an actor JWT
//	  When the actor calls an echo origin with a placeholder header
//	  Then the origin receives a JWT with alg ES384 and the active kid,
//	    whose signature verifies with the P-384 key the IdP publishes
func TestWorkerIdentity(t *testing.T) {
	ctx := t.Context()
	echo := e2e.DeployServerPod(t, ctx, e2e.ServerPod{
		Name:       "identity-echo",
		ImportPath: "go.ate.dev/substrate/internal/e2e/fixtures/testserver",
		Args:       []string{"http"},
		Port:       80, TargetPort: 8080,
	})
	atespace, template := e2e.DeployProbe(t, "identity")

	t.Run("worker pods request P-384 pod certificates", func(t *testing.T) {
		pods, err := e2e.GetClients().K8s.CoreV1().Pods(atespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatalf("listing pods in %s: %v", atespace, err)
		}
		found := 0
		for _, pod := range pods.Items {
			for _, v := range pod.Spec.Volumes {
				if v.Projected == nil {
					continue
				}
				for _, src := range v.Projected.Sources {
					pc := src.PodCertificate
					if pc == nil || pc.SignerName != "podidentity.podcert.ate.dev/identity" {
						continue
					}
					found++
					if pc.KeyType != "ECDSAP384" {
						t.Errorf("pod %s volume %s requests keyType %q, want ECDSAP384", pod.Name, v.Name, pc.KeyType)
					}
				}
			}
		}
		if found == 0 {
			t.Fatalf("no pod in %s projects a podidentity certificate", atespace)
		}
	})

	t.Run("an injected actor JWT is ES384 and verifies against the IdP", func(t *testing.T) {
		const header = "X-Actor-Token"
		host := echo.SvcName()
		ref := testenv.CreateActor(t, ctx, atespace, "identity-jwt", template.GetMetadata().GetName())
		rule := e2e.EgressAllowHTTP(host, host+".cluster.local")
		rule.Http.Effects = &ateapi.HttpRuleEffects{ReplaceHeaders: []*ateapi.CredentialHeader{{
			Header:   header,
			ActorJwt: &ateapi.ActorJwtSource{Audiences: []string{"https://kagente2e.invalid"}, ExpirationSeconds: 600},
		}}}
		e2e.EnsureEgressPolicy(t, ctx, e2e.GetClients(), ref, rule)
		if _, err := e2e.ResumeActorAwaitCapacity(t, ctx, e2e.GetClients(), &ateapi.ResumeActorRequest{Actor: ref}); err != nil {
			t.Fatalf("ResumeActor: %v", err)
		}
		token := fetchInjectedHeader(t, ctx, ref, "http://"+host+"/echoheaders", header)
		verifyES384(t, token, activeJWTAuthority(t, ctx), fetchJWKS(t, ctx))
	})
}

// TestRouterClientCertificateP384 covers the P-384 key internal/podidentity
// generates for a certificate request.
//
//	Scenario: a podidentity certificate carries a P-384 key
//	  Given the podidentity signer
//	  When the e2e router client requests a certificate through internal/podidentity
//	  Then the issued leaf has a P-384 key and an ECDSA-SHA384 signature
func TestRouterClientCertificateP384(t *testing.T) {
	cert := e2e.RouterClientCertificate(t, t.Context(), e2e.RouterClientServiceAccount)
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parsing the issued leaf: %v", err)
	}
	requireP384(t, "router client leaf key", leaf.PublicKey)
	if got := leaf.SignatureAlgorithm; got != x509.ECDSAWithSHA384 {
		t.Errorf("router client leaf is signed with %v, want ECDSA-SHA384", got)
	}
}

func requireP384(t *testing.T, what string, key any) {
	t.Helper()
	ec, ok := key.(*ecdsa.PublicKey)
	if !ok {
		t.Errorf("%s is %T, want *ecdsa.PublicKey", what, key)
		return
	}
	if ec.Curve != elliptic.P384() {
		t.Errorf("%s is on %s, want P-384", what, ec.Curve.Params().Name)
	}
}

// activeJWTAuthority returns the key ID ateapi signs actor JWTs with, after
// checking it is an ES384 key.
func activeJWTAuthority(t *testing.T, ctx context.Context) string {
	t.Helper()
	secret, err := e2e.GetClients().K8s.CoreV1().Secrets(e2e.SystemNamespace()).Get(ctx, "actor-id-jwt-pool", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("reading actor-id-jwt-pool: %v", err)
	}
	pool, err := localjwtauthority.Unmarshal(secret.Data["pool"])
	if err != nil {
		t.Fatalf("decoding actor-id-jwt-pool: %v", err)
	}
	for _, a := range pool.Authorities {
		if a.ID != pool.ActiveForSigning {
			continue
		}
		if a.Algorithm != "ES384" {
			t.Fatalf("active JWT authority %s uses %s, want ES384", a.ID, a.Algorithm)
		}
		requireP384(t, "active JWT authority key", a.SigningKey.Public())
		return a.ID
	}
	t.Fatalf("actor-id-jwt-pool has no authority %q", pool.ActiveForSigning)
	return ""
}

type jwk struct {
	KeyType   string `json:"kty"`
	KeyID     string `json:"kid"`
	Algorithm string `json:"alg"`
	Curve     string `json:"crv"`
	X         string `json:"x"`
	Y         string `json:"y"`
}

// fetchJWKS reads the IdP's published keys through a port-forward, keyed by
// key ID. The IdP certificate is for its in-cluster name, so it is not
// verified: the keys, not the transport, are under test.
func fetchJWKS(t *testing.T, ctx context.Context) map[string]jwk {
	t.Helper()
	cfg, err := ateclient.LoadKubeConfig(e2e.KubeConfig, e2e.KubeContext)
	if err != nil {
		t.Fatalf("loading kubeconfig: %v", err)
	}
	port, stop, err := portforward.ServicePortForward(ctx, cfg, e2e.GetClients().K8s, e2e.SystemNamespace(), e2e.ResourceName("idp"), 443)
	if err != nil {
		t.Fatalf("port-forwarding to the IdP: %v", err)
	}
	defer stop()
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // see above
	}
	resp, err := client.Get(fmt.Sprintf("https://127.0.0.1:%d/openid/v1/jwks", port))
	if err != nil {
		t.Fatalf("fetching the IdP JWKS: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("fetching the IdP JWKS: status %d, body %q, error %v", resp.StatusCode, body, err)
	}
	var set struct{ Keys []jwk }
	if err := json.Unmarshal(body, &set); err != nil {
		t.Fatalf("decoding the IdP JWKS %q: %v", body, err)
	}
	out := map[string]jwk{}
	for _, k := range set.Keys {
		out[k.KeyID] = k
	}
	return out
}

func keyIDs(m map[string]jwk) []string {
	var ids []string
	for id := range m {
		ids = append(ids, id)
	}
	return ids
}

// fetchInjectedHeader has the probe fetch origin with a placeholder in header
// and returns the value the origin received. Route discovery is
// asynchronous, so router errors and non-200 fetches are retried.
func fetchInjectedHeader(t *testing.T, ctx context.Context, ref *ateapi.ObjectRef, origin, header string) string {
	t.Helper()
	rc, err := e2e.NewRouterClient(t, ctx)
	if err != nil {
		t.Fatalf("NewRouterClient: %v", err)
	}
	defer rc.Close()
	path := "/fetch?roots=system&url=" + url.QueryEscape(origin) + "&header=" + url.QueryEscape(header+":placeholder")
	actor := resources.ActorRef{Atespace: ref.GetAtespace(), Name: ref.GetName()}
	var last string
	err = testenv.WaitFor(ctx, 90*time.Second, 2*time.Second, func() (bool, error) {
		resp, err := rc.Get(ctx, actor, path)
		if err != nil {
			return false, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return false, err
		}
		last = string(body)
		var fetched struct{ Status, Error, Body string }
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &fetched) != nil || fetched.Error != "" || fetched.Status != "200" {
			return false, nil
		}
		var echoed struct {
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal([]byte(fetched.Body), &echoed); err != nil {
			return false, err
		}
		last = echoed.Headers[header]
		return last != "" && last != "placeholder", nil
	})
	if err != nil {
		t.Fatalf("fetching %s through actor %s: %v; last response %q", origin, actor, err, last)
	}
	return last
}

// verifyES384 checks a compact JWT's header and verifies its signature with
// the published key wantKID.
func verifyES384(t *testing.T, token, wantKID string, jwks map[string]jwk) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("injected token %q is not a compact JWT", token)
	}
	rawHeader, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decoding the JWT header: %v", err)
	}
	var hdr struct{ Alg, Kid string }
	if err := json.Unmarshal(rawHeader, &hdr); err != nil {
		t.Fatalf("decoding the JWT header %s: %v", rawHeader, err)
	}
	if hdr.Alg != "ES384" || hdr.Kid != wantKID {
		t.Fatalf("JWT header is alg=%q kid=%q, want ES384 and %q", hdr.Alg, hdr.Kid, wantKID)
	}
	key, ok := jwks[hdr.Kid]
	if !ok {
		t.Fatalf("IdP JWKS lacks the JWT's key %q", hdr.Kid)
	}
	pub := &ecdsa.PublicKey{Curve: elliptic.P384(), X: decodeBig(t, key.X), Y: decodeBig(t, key.Y)}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decoding the JWT signature: %v", err)
	}
	if len(sig) != 96 {
		t.Fatalf("JWT signature is %d bytes, want 96 for ES384", len(sig))
	}
	digest := sha512.Sum384([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatal("JWT signature does not verify with the IdP's published key")
	}
}

func decodeBig(t *testing.T, s string) *big.Int {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decoding a JWK coordinate: %v", err)
	}
	return new(big.Int).SetBytes(b)
}
