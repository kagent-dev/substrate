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
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	credentialproviderv1 "k8s.io/kubelet/pkg/apis/credentialprovider/v1"
)

const request = `{"apiVersion":"credentialprovider.kubelet.k8s.io/v1","kind":"CredentialProviderRequest","image":"registry.example.com/agents/app"}`

func TestProvide(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configs   []string
		request   string
		want      map[string]credentialproviderv1.AuthConfig
		wantError string
	}{
		{
			name:    "username and password",
			configs: []string{`{"auths":{"registry.example.com":{"username":"robot$agents","password":"secret"}}}`},
			want:    map[string]credentialproviderv1.AuthConfig{"registry.example.com": {Username: "robot$agents", Password: "secret"}},
		},
		{
			// base64("robot$agents:pa:ss")
			name:    "auth overrides username and password",
			configs: []string{`{"auths":{"registry.example.com":{"username":"other","password":"other","auth":"cm9ib3QkYWdlbnRzOnBhOnNz"}}}`},
			want:    map[string]credentialproviderv1.AuthConfig{"registry.example.com": {Username: "robot$agents", Password: "pa:ss"}},
		},
		{
			name: "registry keys follow the kubelet",
			configs: []string{`{"auths":{
				"https://index.docker.io/v1/":{"username":"a","password":"1"},
				"http://registry.example.com:5000/v2/":{"username":"b","password":"2"},
				"registry.example.com/team/":{"username":"c","password":"3"},
				"docker.io/team":{"username":"d","password":"4"}}}`},
			want: map[string]credentialproviderv1.AuthConfig{
				"index.docker.io":            {Username: "a", Password: "1"},
				"registry.example.com:5000":  {Username: "b", Password: "2"},
				"registry.example.com/team/": {Username: "c", Password: "3"},
				"index.docker.io/team":       {Username: "d", Password: "4"},
			},
		},
		{
			name: "first file wins a registry",
			configs: []string{
				`{"auths":{"registry.example.com":{"username":"first","password":"1"}}}`,
				`{"auths":{"registry.example.com":{"username":"second","password":"2"},"other.example.com":{"username":"other","password":"3"}}}`,
			},
			want: map[string]credentialproviderv1.AuthConfig{
				"registry.example.com": {Username: "first", Password: "1"},
				"other.example.com":    {Username: "other", Password: "3"},
			},
		},
		{
			name:      "auth without a colon",
			configs:   []string{`{"auths":{"registry.example.com":{"auth":"cm9ib3Q="}}}`},
			wantError: "auth must be base64(username:password)",
		},
		{
			name:      "auth that is not base64",
			configs:   []string{`{"auths":{"registry.example.com":{"auth":"!"}}}`},
			wantError: "while decoding auth",
		},
		{
			name:      "registry without a host",
			configs:   []string{`{"auths":{"https://":{"username":"a","password":"1"}}}`},
			wantError: "no host",
		},
		{
			name:      "unsupported request version",
			configs:   []string{`{"auths":{}}`},
			request:   `{"apiVersion":"credentialprovider.kubelet.k8s.io/v1beta1","kind":"CredentialProviderRequest","image":"a"}`,
			wantError: "not supported",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			for i, config := range tc.configs {
				path := filepath.Join(t.TempDir(), ".dockerconfigjson")
				if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					args = append(args, "--docker-config="+path)
				} else {
					args = append(args, "--docker-config", path)
				}
			}
			req := tc.request
			if req == "" {
				req = request
			}
			var stdout bytes.Buffer
			err := run(args, strings.NewReader(req), &stdout)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("run() error = %v, want one containing %q", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("run() error = %v", err)
			}
			var resp credentialproviderv1.CredentialProviderResponse
			if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.APIVersion != "credentialprovider.kubelet.k8s.io/v1" || resp.Kind != "CredentialProviderResponse" {
				t.Errorf("response is %s %s", resp.APIVersion, resp.Kind)
			}
			if resp.CacheKeyType != "Global" {
				t.Errorf("cacheKeyType = %q, want Global", resp.CacheKeyType)
			}
			if diff := cmp.Diff(tc.want, resp.Auth); diff != "" {
				t.Errorf("auth (-want +got):\n%s", diff)
			}
		})
	}
}

// A rotated Secret is served without a restart.
func TestProvideRereadsFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".dockerconfigjson")
	for _, password := range []string{"old", "new"} {
		if err := os.WriteFile(path, []byte(`{"auths":{"registry.example.com":{"username":"robot","password":"`+password+`"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout bytes.Buffer
		if err := run([]string{"--docker-config", path}, strings.NewReader(request), &stdout); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), `"password":"`+password+`"`) {
			t.Errorf("response %s does not carry password %q", stdout.String(), password)
		}
	}
}

func TestProvideFailsOnMissingFile(t *testing.T) {
	err := run([]string{"--docker-config", filepath.Join(t.TempDir(), "missing")}, strings.NewReader(request), &bytes.Buffer{})
	if !os.IsNotExist(err) {
		t.Errorf("run() error = %v, want not exist", err)
	}
	if err := run(nil, strings.NewReader(request), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--docker-config is required") {
		t.Errorf("run() without files error = %v", err)
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	if err := run([]string{"install", dir}, nil, nil); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dir, filepath.Base(self))
	got, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("installed binary differs from the running one")
	}
	info, err := os.Stat(installed)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("installed binary mode = %v, want 0755", info.Mode().Perm())
	}
}
