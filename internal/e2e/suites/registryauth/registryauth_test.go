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

package registryauth

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/internal/ateclient"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/internal/portforward"
)

// The names hack/setup-e2e-private-registry-kind.sh creates.
const (
	registryNamespace = "ate-e2e-registry"
	registryHost      = "registry." + registryNamespace + ".svc.cluster.local"
)

// TestPrivateRegistryPull builds a golden snapshot from an image in a registry
// that requires a token login and serves TLS from a private CA. atelet pulls
// it with the logins and CA of the chart values in
// .github/scripts/helm-e2e/install.sh.
func TestPrivateRegistryPull(t *testing.T) {
	if os.Getenv("E2E_PRIVATE_REGISTRY") == "" {
		t.Skip("requires hack/setup-e2e-private-registry-kind.sh before install, the atelet values in .github/scripts/helm-e2e/install.sh, and E2E_PRIVATE_REGISTRY=1")
	}
	ctx := t.Context()
	clients := e2e.GetClients()

	login, err := clients.K8s.CoreV1().Secrets(registryNamespace).Get(ctx, "registry-login", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	username, password, ok := strings.Cut(string(login.Data["login"]), ":")
	if !ok {
		t.Fatal("Secret registry-login has no username:password")
	}
	ca, err := clients.K8s.CoreV1().ConfigMaps(e2e.SystemNamespace()).Get(ctx, "e2e-registry-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(ca.Data["ca.crt"])) {
		t.Fatal("ConfigMap e2e-registry-ca holds no PEM certificate")
	}

	e2e.DeployServerPod(t, ctx, e2e.ServerPod{
		Name:       "registry",
		Namespace:  registryNamespace,
		ImportPath: "go.ate.dev/substrate/internal/e2e/fixtures/testserver",
		Args:       []string{"registry", "--login-file=/run/login/login", "--tls-cert=/run/tls/tls.crt", "--tls-key=/run/tls/tls.key"},
		Port:       80, TargetPort: 8080, TLSPort: 443,
		Volumes: []corev1.Volume{
			{Name: "login", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "registry-login"}}},
			{Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "registry-tls"}}},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "login", MountPath: "/run/login", ReadOnly: true},
			{Name: "tls", MountPath: "/run/tls", ReadOnly: true},
		},
	})
	// The namespace outlives the test, as it holds the setup's Secrets.
	t.Cleanup(func() {
		cleanupCtx := context.WithoutCancel(ctx)
		if err := clients.K8s.CoreV1().Pods(registryNamespace).Delete(cleanupCtx, "registry", metav1.DeleteOptions{}); err != nil {
			t.Logf("deleting registry pod: %v", err)
		}
		if err := clients.K8s.CoreV1().Services(registryNamespace).Delete(cleanupCtx, "registry", metav1.DeleteOptions{}); err != nil {
			t.Logf("deleting registry service: %v", err)
		}
	})

	// Reach the registry under its in-cluster name, so its certificate and the
	// token realm it names both work from here.
	config, err := ateclient.LoadKubeConfig(e2e.KubeConfig, e2e.KubeContext)
	if err != nil {
		t.Fatal(err)
	}
	localPort, stop, err := portforward.ServicePortForward(ctx, config, clients.K8s, registryNamespace, "registry", 443)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	registryTransport := http.DefaultTransport.(*http.Transport).Clone()
	registryTransport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	registryTransport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", localPort))
	}
	private := func(auth authn.Authenticator) []remote.Option {
		return []remote.Option{remote.WithContext(ctx), remote.WithTransport(registryTransport), remote.WithAuth(auth)}
	}

	source, err := name.ParseReference(e2e.ResolveFixtureImage(t, "go.ate.dev/substrate/internal/e2e/fixtures/probe"), name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := remote.Get(source, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		t.Fatalf("fetching the probe image: %v", err)
	}
	destination, err := name.ParseReference(registryHost + "/e2e/probe:latest")
	if err != nil {
		t.Fatal(err)
	}
	// A digest of its own keeps atelet's node image cache from serving an
	// earlier run's pull.
	run := map[string]string{"dev.ate.e2e/run": rand.Text()}
	robot := &authn.Basic{Username: username, Password: password}
	var digest v1.Hash
	if desc.MediaType.IsIndex() {
		index, indexErr := desc.ImageIndex()
		if indexErr != nil {
			t.Fatal(indexErr)
		}
		index = mutate.Annotations(index, run).(v1.ImageIndex)
		if digest, err = index.Digest(); err != nil {
			t.Fatal(err)
		}
		err = remote.WriteIndex(destination, index, private(robot)...)
	} else {
		image, imageErr := desc.Image()
		if imageErr != nil {
			t.Fatal(imageErr)
		}
		image = mutate.Annotations(image, run).(v1.Image)
		if digest, err = image.Digest(); err != nil {
			t.Fatal(err)
		}
		err = remote.Write(destination, image, private(robot)...)
	}
	if err != nil {
		t.Fatalf("pushing the probe image to the private registry: %v", err)
	}
	image := destination.Context().Digest(digest.String())

	// Without the login, the pull below could not succeed.
	_, err = remote.Head(image, private(authn.Anonymous)...)
	if terr := (*transport.Error)(nil); !errors.As(err, &terr) || terr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous pull error = %v, want 401", err)
	}

	// The golden snapshot boots the template, so atelet pulls the image.
	e2e.DeploySubstrateFixture(t, ctx, clients, e2e.SubstrateFixtureManifests{
		Pool:     "internal/e2e/fixtures/probe/probe.yaml.tmpl",
		Template: "internal/e2e/fixtures/probe/probe-private-registry-template.yaml.tmpl",
	}, "registryauth", nil, e2e.WithTemplateValue("PRIVATE_IMAGE", image.String()))
}
