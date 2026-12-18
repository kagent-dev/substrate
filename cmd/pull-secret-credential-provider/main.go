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

// Command pull-secret-credential-provider is a kubelet credential provider
// that serves the logins in docker-registry Secrets mounted as files. atelet
// pulls actor images itself, so the imagePullSecrets of its pod do not reach
// those pulls. The chart runs this provider through atelet's
// --image-credential-provider-config instead.
//
// Usage:
//
//	pull-secret-credential-provider --docker-config=FILE...  serve one request from stdin
//	pull-secret-credential-provider install DIR             copy this binary into DIR
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	credentialproviderv1 "k8s.io/kubelet/pkg/apis/credentialprovider/v1"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pull-secret-credential-provider:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "install" {
		if len(args) != 2 {
			return fmt.Errorf("usage: install DIR")
		}
		return install(args[1])
	}
	flags := pflag.NewFlagSet("pull-secret-credential-provider", pflag.ContinueOnError)
	dockerConfigs := flags.StringArray("docker-config", nil,
		"a .dockerconfigjson file to serve logins from; repeat for more. A registry in several files gets the login of the first.")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(*dockerConfigs) == 0 {
		return fmt.Errorf("--docker-config is required")
	}
	return provide(*dockerConfigs, stdin, stdout)
}

// install copies the running binary into dir, so a distroless image can hand
// it to atelet through a shared volume.
func install(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	src, err := os.Open(self)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, filepath.Base(self)), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// provide answers one CredentialProviderRequest with every login in the
// files. The caller picks the logins whose keys match the image, so the
// request's image is not read. The files are read on each run, so a rotated
// Secret is served once the caller's cache expires.
func provide(dockerConfigs []string, stdin io.Reader, stdout io.Writer) error {
	var req credentialproviderv1.CredentialProviderRequest
	if err := json.NewDecoder(stdin).Decode(&req); err != nil {
		return fmt.Errorf("while decoding request: %w", err)
	}
	if want := credentialproviderv1.SchemeGroupVersion.String(); req.APIVersion != want {
		return fmt.Errorf("request apiVersion %q is not supported (want %q)", req.APIVersion, want)
	}

	auth := map[string]credentialproviderv1.AuthConfig{}
	for _, path := range dockerConfigs {
		logins, err := readDockerConfig(path)
		if err != nil {
			return err
		}
		for key, login := range logins {
			if _, ok := auth[key]; !ok {
				auth[key] = login
			}
		}
	}
	return json.NewEncoder(stdout).Encode(credentialproviderv1.CredentialProviderResponse{
		TypeMeta: metav1.TypeMeta{
			APIVersion: credentialproviderv1.SchemeGroupVersion.String(),
			Kind:       "CredentialProviderResponse",
		},
		// The response holds every login, whatever the image.
		CacheKeyType: credentialproviderv1.GlobalPluginCacheKeyType,
		Auth:         auth,
	})
}

// dockerConfigEntry is one registry of a .dockerconfigjson file.
type dockerConfigEntry struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Auth is base64("username:password"). It overrides Username and
	// Password, as in the kubelet.
	Auth string `json:"auth"`
}

// readDockerConfig returns the logins in a .dockerconfigjson file, keyed the
// way the kubelet keys a pull Secret's registries.
func readDockerConfig(path string) (map[string]credentialproviderv1.AuthConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Auths map[string]dockerConfigEntry `json:"auths"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("while parsing %s: %w", path, err)
	}
	logins := make(map[string]credentialproviderv1.AuthConfig, len(cfg.Auths))
	for registry, entry := range cfg.Auths {
		key, err := authKey(registry)
		if err != nil {
			return nil, fmt.Errorf("%s: registry %q: %w", path, registry, err)
		}
		login := credentialproviderv1.AuthConfig{Username: entry.Username, Password: entry.Password}
		if entry.Auth != "" {
			decoded, err := base64.StdEncoding.DecodeString(entry.Auth)
			if err != nil {
				return nil, fmt.Errorf("%s: registry %q: while decoding auth: %w", path, registry, err)
			}
			username, password, ok := strings.Cut(string(decoded), ":")
			if !ok {
				return nil, fmt.Errorf("%s: registry %q: auth must be base64(username:password)", path, registry)
			}
			login = credentialproviderv1.AuthConfig{Username: username, Password: strings.Trim(password, "\x00")}
		}
		logins[key] = login
	}
	return logins, nil
}

// authKey turns a .dockerconfigjson registry, such as
// "https://registry.example.com/v1/", into the matchImages-style key of a
// CredentialProviderResponse, "registry.example.com". It follows the
// kubelet's handling of pull Secrets: the scheme is dropped, and a /v1/ or
// /v2/ path stands for the whole host. Docker Hub's hosts become
// index.docker.io, the host go-containerregistry names Hub images by.
func authKey(registry string) (string, error) {
	if !strings.HasPrefix(registry, "https://") && !strings.HasPrefix(registry, "http://") {
		registry = "https://" + registry
	}
	parsed, err := url.Parse(registry)
	if err != nil {
		return "", err
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("no host")
	}
	host := parsed.Host
	if host == "docker.io" || host == "registry-1.docker.io" {
		host = "index.docker.io"
	}
	path := parsed.Path
	if strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v2/") {
		path = path[3:]
	}
	if path == "" || path == "/" {
		return host, nil
	}
	return host + path, nil
}
