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
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/spf13/cobra"
)

// tokenPath is where the registry hands out tokens, the path Harbor uses.
const tokenPath = "/service/token"

// newRegistryHandler serves an in-memory OCI registry that requires a token
// login, as Harbor does: a request without a token gets 401 with a Bearer
// challenge naming tokenPath on the requested host, and tokenPath trades the
// username:password in loginFile, sent as Basic auth, for a token.
func newRegistryHandler(loginFile string) http.Handler {
	images := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var mu sync.Mutex
	tokens := map[string]bool{}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc(tokenPath, func(w http.ResponseWriter, r *http.Request) {
		login, err := os.ReadFile(loginFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		username, password, ok := r.BasicAuth()
		if !ok || username+":"+password != strings.TrimSpace(string(login)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		token := rand.Text()
		mu.Lock()
		tokens[token] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		valid := ok && tokens[token]
		mu.Unlock()
		if !valid {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="https://%s%s",service="testserver-registry"`, r.Host, tokenPath))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		images.ServeHTTP(w, r)
	})
	return mux
}

func newRegistryCmd() *cobra.Command {
	var listenAddress, certFile, keyFile, loginFile string
	cmd := &cobra.Command{
		Use:   "registry",
		Short: "Serve an in-memory OCI registry that requires a Harbor-style token login.",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if loginFile == "" {
				return fmt.Errorf("--login-file is required")
			}
			server := &http.Server{
				Addr:              listenAddress,
				Handler:           newRegistryHandler(loginFile),
				ReadHeaderTimeout: 10 * time.Second,
			}
			log.Printf("testserver registry: listening on %s", listenAddress)
			return serveHTTP(server, certFile, keyFile, httpNextProtos)
		},
	}
	cmd.Flags().StringVar(&listenAddress, "listen", ":8080", "Address the registry serves cleartext HTTP on.")
	cmd.Flags().StringVar(&certFile, "tls-cert", "", "PEM certificate file; with --tls-key, also serves HTTPS on :8443.")
	cmd.Flags().StringVar(&keyFile, "tls-key", "", "PEM private key file; with --tls-cert, also serves HTTPS on :8443.")
	cmd.Flags().StringVar(&loginFile, "login-file", "", "File holding the username:password the token endpoint accepts.")
	return cmd
}
