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
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	"go.ate.dev/substrate/internal/actoridjwt"
	"go.ate.dev/substrate/internal/localjwtauthority"
)

// TestLocalJWTAuthorityES384 covers the Kagent blocks in
// internal/localjwtauthority (localjwtauthority.go, jwks.go, thumbprint.go)
// that add ES384 signing and P-384 JWKS publication. kubectl-ate install
// generates actor-id-jwt-pool with ES384.
func TestLocalJWTAuthorityES384(t *testing.T) {
	pool, id := es384Pool(t)

	// Given a JWT pool generated for ES384
	// When it signs actor claims
	// Then the JWT header is alg=ES384 with the authority's kid, the
	// signature is 96 bytes (r||s, 48 bytes each), and it verifies with
	// SHA-384 against the authority's public key.
	t.Run("signs ES384 JWTs that verify with SHA-384", func(t *testing.T) {
		jwt := signActorJWT(t, pool)
		header, payload, sig := splitJWT(t, jwt)
		if header.Alg != "ES384" {
			t.Fatalf("JWT alg is %q, want ES384", header.Alg)
		}
		if header.Kid != id {
			t.Fatalf("JWT kid is %q, want %q", header.Kid, id)
		}
		if len(sig) != 96 {
			t.Fatalf("signature is %d bytes, want 96", len(sig))
		}
		keys, err := pool.VerificationKeys()
		if err != nil {
			t.Fatal(err)
		}
		pub := verificationKey(t, keys, id)
		digest := crypto.SHA384.New()
		digest.Write([]byte(payload))
		r, s := new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])
		if !ecdsa.Verify(pub, digest.Sum(nil), r, s) {
			t.Fatal("ES384 signature does not verify against the authority key")
		}
	})

	// Given the ES384 pool's verification keys
	// When they are published as a JWKS
	// Then the key is kty=EC, crv=P-384, alg=ES384 with the signing kid, and
	// its x and y coordinates reproduce the public key.
	t.Run("publishes a P-384 JWK", func(t *testing.T) {
		keys, err := pool.VerificationKeys()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := localjwtauthority.JWKS(keys)
		if err != nil {
			t.Fatalf("JWKS: %v", err)
		}
		var got *jwk
		for _, k := range decodeJWKS(t, raw) {
			if k.Kid == id {
				got = &k
			}
		}
		if got == nil {
			t.Fatalf("JWKS has no key with kid %q", id)
		}
		if got.Kty != "EC" || got.Crv != "P-384" || got.Alg != "ES384" {
			t.Fatalf("JWK is kty=%q crv=%q alg=%q, want EC P-384 ES384", got.Kty, got.Crv, got.Alg)
		}
		if !got.PublicKey(t).Equal(verificationKey(t, keys, id)) {
			t.Fatal("JWK coordinates do not reproduce the authority key")
		}
	})

	// Given a P-384 public key
	// When its thumbprint is computed for a default key ID
	// Then Thumbprint accepts it.
	t.Run("thumbprints a P-384 key", func(t *testing.T) {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := localjwtauthority.Thumbprint(&key.PublicKey); err != nil {
			t.Fatalf("Thumbprint(P-384): %v", err)
		}
	})

}

func es384Pool(t *testing.T) (*localjwtauthority.ConcretePool, string) {
	t.Helper()
	wire, id, err := localjwtauthority.GeneratePool("ES384", "")
	if err != nil {
		t.Fatalf("GeneratePool(ES384): %v", err)
	}
	pool, err := localjwtauthority.Unmarshal(wire)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	return pool, id
}

func signActorJWT(t *testing.T, pool *localjwtauthority.ConcretePool) string {
	t.Helper()
	now := time.Now()
	jwt, err := pool.SignJWT(&actoridjwt.Claims{
		Kind:       actoridjwt.KindActor,
		Issuer:     "https://issuer.example",
		Subject:    "actor/a/b",
		Audiences:  []string{"aud"},
		Expiration: now.Add(time.Hour),
		NotBefore:  now.Add(-time.Minute),
		IssuedAt:   now,
		Substrate:  actoridjwt.SubstrateClaims{Atespace: "a", ActorName: "b", ActorUID: "u"},
	})
	if err != nil {
		t.Fatalf("SignJWT: %v", err)
	}
	return jwt
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// splitJWT returns the decoded header, the signed input and the decoded
// signature of a compact JWS.
func splitJWT(t *testing.T, jwt string) (jwtHeader, string, []byte) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts, want 3", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decoding JWT header: %v", err)
	}
	var h jwtHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatalf("parsing JWT header: %v", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decoding JWT signature: %v", err)
	}
	return h, parts[0] + "." + parts[1], sig
}

// verificationKey returns the ECDSA key published for the authority id.
func verificationKey(t *testing.T, keys []*localjwtauthority.VerificationKey, id string) *ecdsa.PublicKey {
	t.Helper()
	for _, k := range keys {
		if k.KeyID == id {
			pub, ok := k.PublicKey.(*ecdsa.PublicKey)
			if !ok {
				t.Fatalf("verification key %s is %T, want ECDSA", id, k.PublicKey)
			}
			return pub
		}
	}
	t.Fatalf("no verification key for authority %s", id)
	return nil
}

type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (k jwk) PublicKey(t *testing.T) *ecdsa.PublicKey {
	t.Helper()
	x, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil {
		t.Fatalf("decoding x: %v", err)
	}
	y, err := base64.RawURLEncoding.DecodeString(k.Y)
	if err != nil {
		t.Fatalf("decoding y: %v", err)
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P384(), append(append([]byte{4}, x...), y...))
	if err != nil {
		t.Fatalf("JWK is not a P-384 point: %v", err)
	}
	return pub
}

func decodeJWKS(t *testing.T, raw []byte) []jwk {
	t.Helper()
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatalf("parsing JWKS: %v", err)
	}
	return set.Keys
}
