<!--
Copyright 2026 The Agent Substrate Authors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# kagente2e

Regression tests for the code inside the fork's `--- Start Kagent ---` /
`--- End Kagent ---` blocks. They show that what those blocks do still works
after an upstream sync.

`internal/forkmarkers` checks that the blocks survived a sync. It doesn't check
whether they still work. Upstream tests can't check that either, because the
blocks change upstream behavior. Fork tests kept beside the code can be lost or
rewritten when a merge conflict is resolved.

This module lives outside the fork's shared tree. It is a separate Go module
(`go.ate.dev/substrate/kagente2e`) that imports substrate through
`replace => ../`. Upstream doesn't have this directory, so a sync can't change
it. When a sync breaks a block's behavior, these tests fail, and the test's
doc comment names the block.

## Layout

| Package | Needs a cluster | What it covers |
|---|---|---|
| `forktest` | no | the harness the suites share, and the CI module discovery in `hack/fork/e2e-modules.sh` and the package selection in `hack/fork/run-e2e.sh` |
| `contract` | no | `internal/` packages called in process: localca, localjwtauthority, credbundle, podidentity, the egress broker client; the podCertificate key type in `manifests/` and in ate-setup's source |
| `atesetup` | no, starts envtest | the built `ate-setup` binary: CA pools, the actor JWT pool, release image labels |
| `identity` | yes | installed CA pools, the actor JWT pool and IdP JWKS, worker pod certificates, injected actor JWTs, podidentity leaves |
| `workers` | yes | a suspended or deleted actor frees its worker |
| `credentials` | yes | the Kubernetes credential provider's namespace and label authorization |
| `install/status` | no | which releases, workloads and Secrets `kubectl ate status` must list |
| `install` | yes | `kubectl ate status`, `kubectl ate admin` defaults, ateapi's workflow deadline |
| `insecure` | yes, its own install | the actor lifecycle with ateapi and atelet talking without TLS |
| `faults` | yes, its own install | ateapi's workflow deadline ending a resume against a paused atelet |

## Scenarios

Each scenario is written in Given/When/Then form in its test's doc comment.

| Scenario | Kagent block | Test |
|---|---|---|
| CA root key is P-384 and survives a marshal round trip | `internal/localca/localca.go` | `contract/TestLocalCAP384` |
| JWT pool signs ES384 and publishes a P-384 JWK | `internal/localjwtauthority/*.go` | `contract/TestLocalJWTAuthorityES384` |
| SEC 1 EC keys and PKCS#1 RSA keys load from a credential bundle | `internal/credbundle` | `contract/TestCredBundleECKeys` |
| PKCS#8 keys still load from a credential bundle | Outcome only: upstream behavior, kept as a control | `contract/TestCredBundleECKeys` |
| Pod identity requests use a P-384 key | `internal/podidentity/podidentity.go` | `contract/TestPodIdentityP384` |
| Every podCertificate projection in `manifests/`, the CSI hostpath driver and the egressprobe test Pod requests `ECDSAP384` | `manifests/ate-install/**/*.yaml`, `manifests/egress-credential-injection/*.yaml`, `hack/third_party/csi-driver-host-path/deploy/csi-hostpath-testing.yaml`, `internal/e2e/fixtures/testserver/egressprobe.yaml.tmpl` | `contract/TestManifestPodCertificatesP384` |
| E2E test servers with service-DNS TLS request a P-384 certificate | `internal/e2e/serverpod.go` | `contract/TestServiceDNSTLSKeyP384` |
| The CSI NFS setup script's podCertificate projection requests `ECDSAP384` | `hack/setup-csi-nfs-kind.sh` | `contract/TestScriptPodCertificatesP384` |
| agentgateway refuses a repeated `ate-target-actor` header on every actor route | `manifests/ate-install/components/agentgateway{,-static-mtls}/configmap.yaml` | `contract/TestAgentgatewayRejectsDuplicateActorHeader` |
| Egress agentgateway mints P-384 leaves | `manifests/ate-install/components/agentgateway/kustomization.yaml` | `contract/TestAgentgatewayEgressCurveP384` |
| Postgres prefers `X25519MLKEM768` key exchange | `manifests/ate-install/postgres/postgres.yaml`, `manifests/ate-install/postgres-size10/postgres-config-patch.yaml` | `contract/TestPostgresPostQuantumKeyExchange` |
| Egress Envoy reaches origins over TLS 1.3 | `manifests/ate-install/atenet-egress.yaml` | `contract/TestEgressUpstreamTLS13` |
| The egress broker requests actor certificates with a P-384 key | `internal/atunnel/egress/credential.go` | `contract/TestEgressBrokerActorKeyP384` |
| Every podCertificate projection in ate-setup's source requests `ECDSAP384` | `cmd/ate-setup/internal/steps/csi.go` | `contract/TestAteSetupPodCertificatesP384` |
| A new actor JWT pool signs ES384 by default; ES384 is accepted and an unknown algorithm refused | `cmd/ate-setup/internal/config/setting.go`, `config/load.go` | `atesetup/TestActorJWTAlgorithm` |
| Every CA pool ate-setup creates has a P-384 root | `cmd/ate-setup/internal/steps/create.go` | `atesetup/TestCAPoolsP384` |
| Release images are labeled with `--source-url`, and an empty one is refused | `cmd/ate-setup/internal/cmd/publish.go`, `steps/publish.go` | `atesetup/TestPublishReleaseImagesSourceURL` |
| Every installed CA pool is P-384 | `internal/localca`, `pkg/kagent/install` | `identity/TestCAPoolsP384` |
| The IdP publishes the active ES384 key | `internal/localjwtauthority` | `identity/TestActorJWTIssuerES384` |
| Worker pods request `ECDSAP384` pod certificates | `cmd/atecontroller/.../workerpool_apply.go` | `identity/TestWorkerIdentity` |
| An injected actor JWT is ES384 and verifies against the IdP | `internal/localjwtauthority` | `identity/TestWorkerIdentity` |
| A podidentity leaf is P-384 | `internal/podidentity/podidentity.go` | `identity/TestRouterClientCertificateP384` |
| Suspending an actor frees its worker within 30 seconds | Outcome only, see Gaps: `UpdateActorAndRelease` in `controlapi/workflow_suspend.go`, `controlapi/worker.go`, `store/atepg/worker_assignment.go` | `workers/TestWorkerRelease` |
| Deleting a running actor frees its worker within 30 seconds | Outcome only, see Gaps: `UpdateActorAndRelease` in `controlapi/workflow_delete.go` | `workers/TestWorkerRelease` |
| Namespace grant and default deny | Outcome only, see Gaps: `cmd/credential-provider/kubernetes-secrets/*.go` | `credentials/TestKubernetesCredentialInjection` |
| A label selector admits a labeled Secret and refuses an unlabeled one or one with the wrong label value | Outcome only, see Gaps: `cmd/credential-provider/kubernetes-secrets/nsauthz.go` | `credentials/TestKubernetesCredentialInjection` |
| `kubectl ate status` lists every expected release, workload and Secret, all healthy | `pkg/kagent/install` | `install/TestKubectlAteStatus`, `install/status/TestProblems` |
| `kubectl ate admin` defaults to P-384 and ES384 | `cmd/kubectl-ate/internal/cmd/admin.go` | `install/TestAdminPoolDefaults` |
| ateapi's `--actor-workflow-deadline` flag defaults to 5m | the flag in `cmd/ateapi/main.go` | `install/TestActorWorkflowDeadlineDefault` |
| Resume, suspend and resume work without TLS | Not proven: fails on the fork today, see Known defect: `cmd/ateapi/main.go`, `controlapi/dialer.go`, `cmd/atelet/main.go` | `insecure/TestInsecureAteletLifecycle` |
| A resume against a hung atelet ends at the workflow deadline, and the actor resumes once atelet answers | `acquireActorLease` in `controlapi/workflow.go`, and the deadline's path from `cmd/ateapi/main.go` through `server/server.go` and `controlapi/service.go` | `faults/TestWorkflowDeadlineEndsHungResume` |

`forktest/TestE2EModules` checks the harness rather than a block. CI finds
the suites with `hack/fork/e2e-modules.sh`, and that script must fail, not
return an empty list, when a module is missing or malformed. Otherwise CI
would pass without running any fork test. `forktest/TestRunE2EPackages`
checks that `run-e2e.sh` passes the `--e2e` flags only to suites that call
`forktest.Main`.

`install`, `insecure` and `faults` read ateapi's flags from its "Final flag values" log
record. kubelet rotates a busy container's log, so a pod that no longer has
that record is logged and left out. If no pod has it, `install` skips, while
`insecure` and `faults` fail, because their lanes exist only to check those
flags.
`forktest/TestStartupRecordLogged` fails if ateapi's `main` stops calling
the function that logs that record, or the message is renamed, so neither
can turn the check into a permanent skip.

## Known defect: actors can't run with an insecure atelet

`insecure/TestInsecureAteletLifecycle` fails. With `--grpc-insecure`, the
Kagent block in `cmd/atelet/main.go` starts neither atelet's ateapi client
nor the worker support broker, because there is no Pod identity to secure
them with. A worker acquires its epoch and reports its sandbox class through
that broker, and the scheduler only places actors on workers that have both
(`scheduling.Registered`). So no worker becomes schedulable, and every resume
fails with `ResourceExhausted: no worker has room for the actor`.

Fixing it means deciding how a worker reaches ateapi without a Pod identity,
which is a product change. Until then `kagent-insecure-e2e` runs only nightly
and on demand.

## Gaps

These Kagent blocks have no test here:

- **The `UpdateActorAndRelease` blocks and the worker cache `Observe` call**
  (`workflow_suspend.go`, `workflow_delete.go`, `workflow_revert.go`,
  `crash.go`, `workflow_worker_delete.go`, `controlapi/worker.go`,
  `store/atepg/worker_assignment.go`). Upstream already releases the worker
  in the actor's transaction. The blocks also return the released worker,
  which only suspend uses, to apply it to the worker cache with `Observe`.
  Upstream already applies a replica's own worker writes to its cache at
  commit, so `Observe` only saves a goroutine hop, or recovers an event the
  local channel dropped when full. No cluster test can tell these apart
  without product hooks. `workers` checks that the release still works, and
  passes without the blocks. The build checks the other callers.
- **kubectl-ate's single error print (`root.go`) and `-` for stdin
  (`validation.go`).** CI passes the install config on stdin with `-c -`,
  so stdin is used but no test checks it.
- **The key type in `demos/egress/test-egress.sh`.** It is a demo script
  that no install uses.
- **The Envoy TLS maximum in `cmd/atenet/internal/router/xds.go`.** CI runs
  the agentgateway dataplane.
- **The credential provider's Kagent blocks**
  (`cmd/credential-provider/kubernetes-secrets`): a nil authorizer denies,
  policy files are parsed strictly, policy and URI names are validated,
  Kubernetes read errors return a generic message, and `--injector-identity`
  must be a SPIFFE URI. Namespace grants and label selectors are upstream,
  and the Helm install always configures an authorizer, so `credentials`
  passes without these blocks. That package is `main`, so these tests can't
  import it; its own unit tests, which run in the fork, cover the nil
  authorizer and the validation.
- **Changes to the ateapi store, storecontract, and functionaltest harness
  signatures.** The upstream tests that run in the fork cover these.

## Running

The contract tests run anywhere:

```sh
go -C kagente2e test -count=1 ./...
```

The E2E suites need a kind cluster set up as the `kagent-helm-e2e` workflow sets it
up. That means `.github/scripts/kagent-helm-e2e/install.sh`, which applies every fork
suite's `values.yaml`, and the agentgateway dataplane:

```sh
E2E_ATENET_DATAPLANE=agentgateway hack/fork/run-e2e.sh kagente2e -v -args --no-color
hack/fork/run-e2e.sh kagente2e ./workers -v -run TestWorkerRelease
```

By default `hack/fork/run-e2e.sh` runs every package whose tests call
`forktest.Main`, which defines the `--e2e` flags. Tests that only use other
`forktest` helpers, such as `contract`, are left out. `insecure` skips itself there. It needs its own install, which
`kagent-insecure-e2e.yaml` runs every night and on demand:

```sh
INSECURE=1 .github/scripts/kagent-helm-e2e/install.sh
E2E_ATELET_INSECURE=1 hack/fork/run-e2e.sh kagente2e ./insecure -v
```

`faults` also skips itself unless `E2E_FAULTS=1`. It pauses atelet with
`docker exec` into the kind node, so it needs kind and an install with a
short workflow deadline. `kagent-faults-e2e.yaml` runs it:

```sh
ACTOR_WORKFLOW_DEADLINE=10s .github/scripts/kagent-helm-e2e/install.sh
E2E_FAULTS=1 hack/fork/run-e2e.sh kagente2e ./faults -v
```

## CI

CI finds fork test modules with `hack/fork/e2e-modules.sh` and runs each one:

- `kagent-helm-e2e` / `fork-contract` checks that each module's `go.mod` is tidy,
  and that it builds each dependency at the version the root `go.mod` ships
  (`hack/fork/check-module-versions.sh`). Tidy never lowers a version, so a
  module copied from a newer branch would otherwise test the release's code
  against dependencies the release doesn't ship. It then runs vet and
  `go test -count=1 ./...`. The tests read files outside
  the module, which Go's test cache doesn't track. Without `--e2e`, the
  cluster suites do nothing.
- `kagent-helm-e2e` / `e2e-test (gvisor|microvm)` runs each module's cluster suites
  after the upstream suites, writing one JUnit file per module. They run before
  the egress credential suite, which resets the provider policy that
  `credentials` relies on.
- `kagent-insecure-e2e` runs the insecure lane, which currently fails (see
  the known defect above).
- `kagent-faults-e2e` runs the faults lane on pull requests, on pushes to
  `main` and release branches, nightly and on demand.
- `kagent-release-nightly` runs the faults lane on each release
  branch every night. GitHub runs `schedule` triggers only on the default
  branch, so the lanes' own schedules never test a release branch.
