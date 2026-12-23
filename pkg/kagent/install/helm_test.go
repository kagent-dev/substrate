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

package install

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"go.ate.dev/substrate/internal/testenv"
	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const pendingJob = `apiVersion: batch/v1
kind: Job
metadata:
  name: bucket-init
spec:
  template:
    spec:
      restartPolicy: Never
      containers:
      - name: init
        image: example.invalid/init
`

// Steps after a chart install, such as staging microVM assets into the RustFS
// bucket, rely on the chart's Jobs having finished. envtest runs no Job
// controller, so the test marks each Job as running and never completes it: a
// release that waits for Jobs must time out rather than accept a running Job.
func TestHelmWaitsForJobs(t *testing.T) {
	if testing.Short() {
		t.Skip("needs envtest")
	}
	cfg, stop := testenv.Start()
	t.Cleanup(stop)
	h := newHelmClient(writeKubeconfig(t, cfg), "", nil)
	startJobs(t, kubernetes.NewForConfigOrDie(cfg))

	withJob := func(version string) *chart.Chart {
		return &chart.Chart{
			Metadata:  &chart.Metadata{APIVersion: chart.APIVersionV2, Name: "jobs", Version: version},
			Templates: []*common.File{{Name: "templates/job.yaml", Data: []byte(pendingJob)}},
		}
	}
	const timeout = 3 * time.Second

	t.Run("install", func(t *testing.T) {
		r := release{name: "install-jobs", namespace: "install-jobs"}
		_, err := h.install(context.Background(), r, withJob("0.1.0"), nil, timeout)
		if err == nil {
			t.Fatal("install returned before the chart's Job completed")
		}
	})

	t.Run("upgrade", func(t *testing.T) {
		r := release{name: "upgrade-jobs", namespace: "upgrade-jobs"}
		empty := &chart.Chart{Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: "jobs", Version: "0.1.0"}}
		if _, err := h.install(context.Background(), r, empty, nil, timeout); err != nil {
			t.Fatalf("installing a chart without Jobs: %v", err)
		}
		_, err := h.upgrade(context.Background(), r, withJob("0.2.0"), nil, timeout)
		if err == nil {
			t.Fatal("upgrade returned before the chart's Job completed")
		}
	})
}

// startJobs marks every Job as running, as a Job controller would once its
// pod starts.
func startJobs(t *testing.T, cs kubernetes.Interface) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			jobs, err := cs.BatchV1().Jobs("").List(ctx, metav1.ListOptions{})
			if err == nil {
				for i := range jobs.Items {
					job := &jobs.Items[i]
					if job.Status.StartTime != nil {
						continue
					}
					now := metav1.Now()
					job.Status.StartTime = &now
					job.Status.Active = 1
					_, _ = cs.BatchV1().Jobs(job.Namespace).UpdateStatus(ctx, job, metav1.UpdateOptions{})
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
}

func writeKubeconfig(t *testing.T, cfg *rest.Config) string {
	t.Helper()
	kc := clientcmdapi.NewConfig()
	kc.Clusters["envtest"] = &clientcmdapi.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData}
	kc.AuthInfos["envtest"] = &clientcmdapi.AuthInfo{ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData, Token: cfg.BearerToken}
	kc.Contexts["envtest"] = &clientcmdapi.Context{Cluster: "envtest", AuthInfo: "envtest"}
	kc.CurrentContext = "envtest"
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*kc, path); err != nil {
		t.Fatal(err)
	}
	return path
}
