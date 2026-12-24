# Foreverbull Helm chart

Installs the six platform workloads into the release namespace (default
`foreverbull`). See [deploy/README.md](../../README.md) for the cluster
contract, value keys, and Kind host-port mappings.

```bash
# Local Kind
helm upgrade --install foreverbull deploy/helm/foreverbull \
  --namespace foreverbull \
  --create-namespace \
  --set expose.hostPort=true \
  --set credentials.allowDefaults=true \
  --set global.imageTag=local

# Remote
helm upgrade --install foreverbull deploy/helm/foreverbull \
  --kubeconfig /path/to/kubeconfig \
  --kube-context my-context \
  --namespace my-namespace \
  --create-namespace \
  --set expose.hostPort=false
```

`ingress.tls` defaults to false, so this install does not publish a Traefik
route. Set `ingress.tls=true` together with `ingress.host` and
`ingress.clusterIssuer` when the cluster already has Traefik and a
cert-manager ClusterIssuer. `ingress.host` is a dedicated DNS name, such as
`grpc.example.com`, not the web UI host. The route matches every path. See
[deploy/README.md](../../README.md).

By default `broker.auth.enabled` is false, so the broker accepts requests
without signing in. To turn on authentication for a remote cluster behind
Traefik, see [Authentication](../../README.md#authentication). The chart
does not create the admin, GitHub OAuth, or Grafana token Secrets, and it
does not mint the token.

Generated Postgres/MinIO credentials live in Secret
`foreverbull-credentials` in the release namespace and are reused on
upgrade via a live-cluster lookup. Read them back with:

```bash
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.postgres-password}' | base64 -d; echo
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.minio-accessKey}' | base64 -d; echo
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.minio-secretKey}' | base64 -d; echo
```

To use a Secret you created, set `credentials.existingSecret` to its
name. The chart does not create that Secret and does not generate
passwords. Leave `postgres.password`, `minio.accessKey`, and
`minio.secretKey` empty. If you set them too, the install stops.

```bash
kubectl create secret generic platform-credentials \
  --namespace <namespace> \
  --from-literal=postgres-password='<url-safe-password>' \
  --from-literal=minio-accessKey='<url-safe-access-key>' \
  --from-literal=minio-secretKey='<url-safe-secret-key>'
```

Keys are `postgres-password`, `minio-accessKey`, and `minio-secretKey`.
Every value must be URL-safe (letters, digits, and `-._~`), because the
Postgres password goes into `POSTGRES_URL` as it is, and the chart can't
check a Secret you created. The chart doesn't read the Secret during
install either, so a missing Secret or key shows up only when the pods
start, as `CreateContainerConfigError`. If this namespace already has a
Postgres database, `postgres-password` must be the password that
database was created with. Postgres ignores a new password after its
first start, so a different one locks the broker and Zipline out, and
the chart doesn't check it. Install or upgrade with
`--set credentials.existingSecret=platform-credentials`.

Upgrading a release installed before Secret `foreverbull-credentials`
existed: follow
[Upgrading an existing remote install](../../README.md#upgrading-an-existing-remote-install)
first. The chart fails that upgrade until the old credentials are
migrated; never apply offline `helm template` output, which generates
new random credentials on every render.

Do not pass broker credentials as chart values. `broker.trading.enabled` stays false.
Optional Secret `foreverbull-trading` key `profiles.yaml` is mounted at `/etc/foreverbull/profiles.yaml`.

## Service pods

The broker creates one pod per registered service. The chart does not list
those pods. It does set the account, the limits, and the DNS they may use.

`broker.services.maxRunning` is how many of those pods may be running or
starting at once (`SERVICE_POD_MAX_RUNNING`, default 8). A value outside
1–64 fails `helm template`. `POST /api/services` and a refresh refuse with
409 when the count is already there. `fbull service stop <image>` removes
a running pod for that image.

`broker.services.resources` is the request and limit (`100m` / `256Mi`
request, `1` CPU, `1Gi` memory, `1Gi` ephemeral storage). A value that is
not a Kubernetes quantity, or a limit below its request, fails `helm template`.
`serviceAccount.servicePods` creates ServiceAccount `foreverbull-service`
with `automountServiceAccountToken: false` and no Role. An upgrade that
reuses values from before `servicePods` existed still renders that account.

Service pods and Grafana may resolve DNS only through the pods selected by
`networkPolicy.dns` (default `k8s-app: kube-dns` in `kube-system`, UDP and
TCP 53). A cluster that runs NodeLocal DNSCache does not use those pods.
Set `networkPolicy.dns.namespace` and `networkPolicy.dns.podLabels` to the
cache, or service pods and Grafana cannot resolve names.

## 🔒️ Workload user

Broker and Zipline run as uid `10001`. Grafana runs as uid `472`, with
`fsGroup: 472`. Postgres runs as uid and gid `70`, with `fsGroup: 70`.
NATS and MinIO run as uid `1000`, with `fsGroup: 1000`. Each of those
containers sets `runAsNonRoot`, `seccompProfile: RuntimeDefault`,
`allowPrivilegeEscalation: false`, and drops every capability. The
policy is part of the template for every install, including local Kind
(`expose.hostPort=true`). Details:
[Container security](../../README.md#container-security).

Report a vulnerability through [SECURITY.md](../../../SECURITY.md).
