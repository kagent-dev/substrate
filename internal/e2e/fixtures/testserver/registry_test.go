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

package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestRegistryRequiresTokenLogin(t *testing.T) {
	loginFile := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(loginFile, []byte("robot:secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(newRegistryHandler(loginFile))
	t.Cleanup(server.Close)
	ref, err := name.ParseReference(strings.TrimPrefix(server.URL, "https://") + "/agents/app:v1")
	if err != nil {
		t.Fatal(err)
	}
	options := func(auth authn.Authenticator) []remote.Option {
		return []remote.Option{remote.WithTransport(server.Client().Transport), remote.WithAuth(auth), remote.WithContext(t.Context())}
	}

	if err := remote.Write(ref, empty.Image, options(&authn.Basic{Username: "robot", Password: "secret"})...); err != nil {
		t.Fatalf("push with the login: %v", err)
	}
	if _, err := remote.Head(ref, options(&authn.Basic{Username: "robot", Password: "secret"})...); err != nil {
		t.Fatalf("pull with the login: %v", err)
	}
	for _, tc := range []struct {
		name string
		auth authn.Authenticator
	}{
		{"anonymous", authn.Anonymous},
		{"wrong password", &authn.Basic{Username: "robot", Password: "wrong"}},
	} {
		_, err := remote.Head(ref, options(tc.auth)...)
		var terr *transport.Error
		if !errors.As(err, &terr) || terr.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s pull error = %v, want 401", tc.name, err)
		}
	}
}
