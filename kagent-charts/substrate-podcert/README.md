# substrate-podcert

Install the Substrate certificate controller once per cluster, independently
of the application release. It issues service DNS and pod identity certificates
and publishes their cluster trust bundles. It does not require PostgreSQL or
a certificate issued by itself.

The cluster must serve Pod Certificates and Cluster Trust Bundles. Kubernetes
1.37 and later serve them at `certificates.k8s.io/v1` by default. On Kubernetes
1.36, enable `ClusterTrustBundle`, `ClusterTrustBundleProjection`, and
`PodCertificateRequest`, including the `certificates.k8s.io/v1beta1` API.
Kubernetes 1.35 and earlier are not supported.
Create `service-dns-ca-pool`, `pod-identity-ca-pool`, and `postgres-ca-pool`
Secrets in the controller's namespace before installation. Each Secret must
contain a signing pool in its `pool` key. The existing setup command creates
these in the default namespace:

```sh
go run ./cmd/ate-setup create podcertificate-controller-cas
helm upgrade --install substrate-podcert ./kagent-charts/substrate-podcert \
  --namespace podcertificate-controller-system --create-namespace \
  --wait --timeout=5m
hack/install-postgres.sh --kind
```

Then prepare the application authentication resources and install the Substrate
application chart. The controller's namespace is the Helm release namespace;
if selecting another namespace, provision all CA-pool Secrets there.

Set `postgresClientNamespace` to the namespace containing the Substrate API
server. It defaults to `ate-system`. Set `postgresClientServiceAccount` to the API
server ServiceAccount name; it defaults to `ate-api-server`. Other application
release names prefix this name (for example, `team-ate-api-server`).

Use `postgresClients` to authorize additional service accounts to request fixed
PostgreSQL login identities. Entries use
`namespace/service-account=username[,username]` form. The controller refuses
to start when an entry names `postgres`, `substrate_owner_user` or
`substrate_readwrite_user`.

The default list holds `ate-system/atenet-egress=agentgateway_user`, the login of
the egress gateway's catalog. Helm replaces lists, so when you set your own,
repeat that entry if you turn the catalog on. Change its namespace if Substrate
runs outside `ate-system`.

Configure the controller image through `image.registry`, `image.repository`,
and `image.tag`. `global.imageRegistry` overrides the registry, and
`imagePullSecrets` and `global.imagePullSecrets` are merged for the controller pod.

`podLabels` adds labels to the controller pod, next to its `app` label, which
they cannot replace.

For an existing installation, the controller resources must be transferred out
of the application release before the new release can own them. Installing this
chart over resources still owned by the application release fails Helm ownership
validation. Perform the release split during a planned installation update;
do not delete the existing CA-pool Secrets.

Set `resources.requests` and `resources.limits` on this release to size the
controller container. Defaults are `10m` CPU and `64Mi` memory requests, with
`500m` CPU and `256Mi` memory limits. For example:

```yaml
resources:
  requests:
    cpu: 100m
    memory: 128Mi
  limits:
    cpu: "1"
    memory: 512Mi
```
