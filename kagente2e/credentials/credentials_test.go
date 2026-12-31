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

package credentials

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/e2e"
	"go.ate.dev/substrate/internal/resources"
)

// labelKey is the selector label values.yaml grants the labeled atespace.
const labelKey = "kagent.dev/e2e-credential"

// TestKubernetesCredentialInjection checks the outcome of namespace and label
// authorization in cmd/credential-provider/kubernetes-secrets. The
// authorization is upstream and passes without the Kagent blocks there; see
// the README's Gaps. It needs the
// Helm values in values.yaml, and runs real actors against a local HTTP origin
// through the installed gateway. The origin answers /credential with 204 only
// when the bearer token matches the Secret, and 401 otherwise.
//
//	Scenario: no credential rule
//	  Given an actor whose egress rule injects nothing
//	  When it calls the origin with a placeholder Authorization header
//	  Then the origin answers 401
//
//	Scenario: injection needs a placeholder
//	  Given an actor whose rule injects a granted Secret
//	  When it calls the origin without an Authorization header
//	  Then the origin answers 401
//
//	Scenario: granted namespace
//	  Given an atespace granted its own namespace
//	  When its actor calls the origin with a placeholder
//	  Then the gateway injects the Secret and the origin answers 204
//
//	Scenario: atespace without a grant
//	  Given an atespace with no policy and the same URI already fetched
//	  When its actor calls the origin with a placeholder
//	  Then the gateway refuses with 403
//
//	Scenario: namespace outside the grant
//	  Given a granted atespace whose own Secret was injected, and a Secret in another namespace
//	  When its actor references that Secret
//	  Then the gateway refuses with 403
//
//	Scenario: label selector admits a labeled Secret
//	  Given an atespace whose grant has secretSelector {kagent.dev/e2e-credential: allowed}
//	  When its actor references a Secret with that label
//	  Then the origin answers 204
//
//	Scenario: label selector refuses an unlabeled Secret
//	  Given the same grant, which admitted the labeled Secret, and a Secret holding the same token without the label
//	  When its actor references that Secret
//	  Then the gateway refuses with 403
//
//	Scenario: label selector refuses a Secret with the wrong label value
//	  Given the same grant, which admitted the labeled Secret, and a Secret labeled kagent.dev/e2e-credential: denied
//	  When its actor references that Secret
//	  Then the gateway refuses with 403
//
// Each refusal first needs its positive case to have passed, and runs that
// case itself when a -run filter left it out, so a refusal is never checked
// against a grant that admits nothing.
func TestKubernetesCredentialInjection(t *testing.T) {
	ctx := t.Context()
	clients := e2e.GetClients()
	namespace, template := e2e.DeployProbe(t, "credentials")
	deniedAtespace, deniedTemplate := e2e.DeployProbe(t, "credentials-denied")
	labeledAtespace, labeledTemplate := e2e.DeployProbe(t, "credentials-labeled")
	otherNamespace := e2e.CreateNamespace(t).Name

	for _, secret := range []struct {
		namespace, name string
		labels          map[string]string
	}{
		{namespace, "allowed", nil},
		{otherNamespace, "allowed", nil},
		{labeledAtespace, "labeled", map[string]string{labelKey: "allowed"}},
		{labeledAtespace, "unlabeled", nil},
		{labeledAtespace, "wrong-value", map[string]string{labelKey: "denied"}},
	} {
		_, err := clients.K8s.CoreV1().Secrets(secret.namespace).Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: secret.name, Labels: secret.labels},
			Data:       map[string][]byte{"token": []byte("e2e-credential-token")},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	e2e.DeployServerPod(t, ctx, e2e.ServerPod{
		Name: "credential-origin", Namespace: namespace,
		ImportPath: "go.ate.dev/substrate/internal/e2e/fixtures/testserver",
		Args:       []string{"http", "--authorization-file=/run/token/token"},
		Port:       80, TargetPort: 8080,
		Volumes: []corev1.Volume{
			{Name: "token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "allowed"}}},
		},
		VolumeMounts: []corev1.VolumeMount{{Name: "token", MountPath: "/run/token", ReadOnly: true}},
	})
	// Match the DNS query's fully qualified name in the egress policy.
	host := "credential-origin." + namespace + ".svc.cluster.local"
	router, err := e2e.NewRouterClient(t, ctx)
	require.NoError(t, err)
	t.Cleanup(router.Close)
	// Keep the successful actor alive through the cache-isolation check.
	suite := t
	type credentialCase struct {
		name, secretNamespace, secret, authorization, want string
		// requires names the positive case that must pass first.
		requires string
	}
	cases := []credentialCase{
		{"without-injection", "", "", "placeholder", "401", ""},
		{"without-placeholder", namespace, "allowed", "", "401", ""},
		{"allowed", namespace, "allowed", "placeholder", "204", ""},
		{"atespace-denied", namespace, "allowed", "placeholder", "403", "allowed"},
		{"namespace-denied", otherNamespace, "allowed", "placeholder", "403", "allowed"},
		{"selector-labeled", labeledAtespace, "labeled", "placeholder", "204", ""},
		{"selector-unlabeled", labeledAtespace, "unlabeled", "placeholder", "403", "selector-labeled"},
		{"selector-wrong-value", labeledAtespace, "wrong-value", "placeholder", "403", "selector-labeled"},
	}
	byName := map[string]credentialCase{}
	for _, tc := range cases {
		byName[tc.name] = tc
	}
	passed := map[string]bool{}
	var check func(t *testing.T, tc credentialCase)
	check = func(t *testing.T, tc credentialCase) {
		if req := tc.requires; req != "" && !passed[req] {
			t.Run(req, func(t *testing.T) { check(t, byName[req]) })
			if !passed[req] {
				t.Fatalf("positive case %s did not pass, so this refusal would prove nothing", req)
			}
		}
		{
			atespace, actorTemplate := namespace, template
			actorName := tc.name
			switch tc.name {
			case "atespace-denied":
				// Use the already-fetched URI from an ungranted atespace so an
				// incorrectly shared gateway cache cannot bypass authorization.
				atespace, actorTemplate = deniedAtespace, deniedTemplate
				actorName = "allowed"
			case "selector-labeled", "selector-unlabeled", "selector-wrong-value":
				atespace, actorTemplate = labeledAtespace, labeledTemplate
			}
			actor := &ateapi.ObjectRef{Atespace: atespace, Name: actorName}
			_, _ = clients.SubstrateAPI.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: actor})
			_, _ = clients.SubstrateAPI.DeleteActor(ctx, &ateapi.DeleteActorRequest{Actor: actor})
			_, err := clients.SubstrateAPI.CreateActor(ctx, &ateapi.CreateActorRequest{Actor: &ateapi.Actor{
				Metadata:      &ateapi.ResourceMetadata{Atespace: atespace, Name: actorName},
				ActorTemplate: &ateapi.ObjectRef{Atespace: atespace, Name: actorTemplate.GetMetadata().GetName()},
			}})
			require.NoError(t, err)
			cleanupTest := t
			if tc.name == "allowed" {
				cleanupTest = suite
			}
			cleanupTest.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				_, _ = clients.SubstrateAPI.SuspendActor(cleanupCtx, &ateapi.SuspendActorRequest{Actor: actor})
				_, err := clients.SubstrateAPI.DeleteActor(cleanupCtx, &ateapi.DeleteActorRequest{Actor: actor})
				if err != nil {
					cleanupTest.Errorf("delete actor %s/%s: %v", atespace, actorName, err)
				}
			})
			rule := e2e.EgressAllowHTTP(host)
			if tc.secret != "" {
				rule.Http.Effects = &ateapi.HttpRuleEffects{ReplaceHeaders: []*ateapi.CredentialHeader{{
					Header: "authorization", Prefix: "Bearer ",
					CredentialUri: fmt.Sprintf("ate-secret://k8s.io/default/%s/%s/token", tc.secretNamespace, tc.secret),
				}}}
			}
			e2e.EnsureEgressPolicy(t, ctx, clients, actor, rule)
			_, err = clients.SubstrateAPI.ResumeActor(ctx, &ateapi.ResumeActorRequest{Actor: actor})
			require.NoError(t, err)
			path := "/fetch?roots=system&url=" + url.QueryEscape("http://"+host+"/credential")
			if tc.authorization != "" {
				path += "&header=" + url.QueryEscape("Authorization:"+tc.authorization)
			}
			// Route discovery is asynchronous. Retries require the precise status;
			// transport errors never pass.
			deadline := time.Now().Add(90 * time.Second)
			for {
				resp, err := router.Get(ctx, resources.ActorRef{Atespace: atespace, Name: actorName}, path)
				var body []byte
				if err == nil {
					body, err = io.ReadAll(resp.Body)
					resp.Body.Close()
					var result struct{ Status, Error string }
					if err == nil && resp.StatusCode == http.StatusOK && json.Unmarshal(body, &result) == nil && result.Error == "" {
						if result.Status == tc.want {
							break
						}
						// Waiting for routes can't turn an accepted credential
						// into a refused one.
						if result.Status == "204" {
							t.Fatalf("want origin status %s; the origin accepted the credential: %s", tc.want, body)
						}
					}
				}
				if time.Now().After(deadline) {
					t.Fatalf("want origin status %s; last response: %s; error: %v", tc.want, body, err)
				}
				time.Sleep(2 * time.Second)
			}
			passed[tc.name] = true
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { check(t, tc) })
	}
}
