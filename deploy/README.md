# Cluster install (Kind + Helm)

One Helm chart (`deploy/helm/foreverbull`) installs the six platform workloads.
`fbenv` is the CLI installer; you can also `helm upgrade --install` by hand.

- Local default: Kind cluster `foreverbull`, namespace `foreverbull`, chart
  installed into it (`expose.hostPort=true`).
- Remote: `helm upgrade --install` against a user kubeconfig/context/namespace
  (`expose.hostPort=false`).
- Broker does **not** mount `/var/run/docker.sock`. Extra strategy-worker pods
  use in-cluster Kubernetes (ServiceAccount RBAC).
- Go/Python Testcontainers stay on Docker. Do **not** convert unit/component
  tests to Kind.

Chart details: [helm/foreverbull/README.md](helm/foreverbull/README.md).
CLI: [client/cli/README.md](../client/cli/README.md).

## Six workloads

In-cluster DNS names match the Service object names.

| Workload | K8s Service DNS | Image (default) | Host port (local Kind) |
| --- | --- | --- | --- |
| Postgres | `postgres` | `postgres:13.3-alpine` | `5432` |
| NATS JetStream | `nats` | `nats:2.10-alpine` | `4222` |
| Minio | `minio` | `pgsty/silo:RELEASE.2026-09-16T00-00-00Z` | `9000` |
| Zipline | `zipline` | `ghcr.io/lhjnilsson/zipline:{tag}` | none (in-cluster gRPC `:50055`) |
| Foreverbull broker | `foreverbull` | `ghcr.io/lhjnilsson/foreverbull:{tag}` | `50055`, `8080`, `27000`–`27015` |
| Grafana | `grafana` | `ghcr.io/lhjnilsson/fb-grafana:{tag}` | `3000` |

`{tag}` is `images.*.tag` or `global.imageTag`. The three app images are `global.imageRepository` plus their short `images.*.repository` name (`foreverbull`, `zipline`, `fb-grafana`); a repository name containing `/` is used as-is. A tag that starts with `sha256:` is rendered as `repository@sha256:…` so a release can pin a digest. Any other tag, including `sha-<shortsha>`, stays `repository:tag`. `fbenv` sets `global.imageRepository` from its own `IMAGE_REPOSITORY` (`ghcr.io/lhjnilsson`) and `global.imageTag` to `latest` (published nightly), or to `local` with `VERSION=local`.

### Host ports (local Kind)

Published on the host when `expose.hostPort=true` (local CLI):

| Port | Service |
| --- | --- |
| `5432` | Postgres |
| `4222` | NATS |
| `9000` | Minio |
| `50055` | Foreverbull gRPC (Python stubs: `localhost:50055`) |
| `8080` | Foreverbull HTTP (page and `/api`: `localhost:8080`) |
| `27000`–`27015` | Backtest NNG (`BACKTEST_PORT_RANGE_START` / `END`) |
| `3000` | Grafana |

`deploy/kind/cluster.yaml` maps each of those 1:1 onto the Kind control-plane
node (`hostPort` == `containerPort`). The chart sets matching container
`hostPort` when `expose.hostPort=true`. NodePort is not used: these ports are
outside `30000`–`32767`.

Every one of those ports must be free on the host when the Kind cluster is
created. A taken port makes `kind create cluster` fail. See
[Troubleshooting](../README.md#troubleshooting) in the root README for how to
find the process and recreate the cluster, and
[Host resources](../README.md#host-resources) for the CPU, memory, and disk the
six workloads need.

Remote installs leave `expose.hostPort=false` (ClusterIP only). Point the CLI
and Python stubs at `remote.broker_address` or `FOREVERBULL_BROKER_ADDRESS`.

On local Kind, `5432`, `4222`, `9000`, and `3000` ignore role. Sharing a
backtest does not close them. See [Authentication](#authentication).

### In-cluster env (broker)

Matches `internal/environment/env.go` plus chart overrides. The broker
checks every setting at startup and exits with one line per bad variable.
`POSTGRES_URL`, `NATS_URL`, `MINIO_URL`, `MINIO_ACCESS_KEY`, and
`MINIO_SECRET` have no default and must be set. A boolean is `true`,
`false`, `1`, or `0` in any case; `yes`, `on`, and the like stop startup.

| Variable | Value |
| --- | --- |
| `POSTGRES_URL` | `postgres://foreverbull:$(POSTGRES_PASSWORD)@postgres:5432/foreverbull` |
| `NATS_URL` | `nats://nats:4222`. The password is not in this URL |
| `NATS_USER` / `NATS_PASSWORD` | User `broker`. The password is Secret `foreverbull-nats` key `password` |
| `MINIO_URL` | `minio:9000` |
| `MINIO_ACCESS_KEY` / `MINIO_SECRET` | From Secret `foreverbull-credentials`, or from the Secret named in `credentials.existingSecret` when that's set. Local Kind: `minioadmin` / `minioadmin` |
| `MINIO_SECURE` | `false`. The in-cluster MinIO serves plain HTTP. Set `true` for a MinIO behind TLS |
| `SERVER_ADDRESS` | `foreverbull` |
| `ZIPLINE_CONTAINER_NAME` | `zipline` |
| `POD_NAMESPACE` | pod namespace (fieldRef) |
| `POD_NAME` / `POD_UID` | The broker pod's name and uid (fieldRef). Service pods set an ownerReference to that pod. Both empty means no owner; exactly one set stops the broker |
| `SERVICE_POD_SERVICE_ACCOUNT` | `foreverbull-service` when `serviceAccount.servicePods.create` is true. Empty leaves the service pod's account unset |
| `SERVICE_POD_PULL_POLICY` | Unset unless `broker.services.pullPolicy` is `Always`, `IfNotPresent`, or `Never`. Unset keeps the default: a `:local` tag and a pinned digest use `IfNotPresent`, and any other tag uses `Always`. Any other value stops the broker |
| `SERVICE_POD_CPU_REQUEST` | `100m` (`broker.services.resources.requests.cpu`) |
| `SERVICE_POD_MEMORY_REQUEST` | `256Mi` |
| `SERVICE_POD_CPU_LIMIT` | `1` |
| `SERVICE_POD_MEMORY_LIMIT` | `1Gi` |
| `SERVICE_POD_EPHEMERAL_STORAGE_LIMIT` | `1Gi` |
| `GRPC_PORT` | `50055` |
| `HTTP_PORT` | `8080` |
| `BACKTEST_PORT_RANGE_START` / `END` | `27000` / `27015` |
| `LOG_LEVEL` | `debug` local (`fbenv`); chart default `warning`. Only `debug`, `info`, `warning`, and `error` start |
| `FINANCE_TASK_TIME_LIMIT` | unset (`2h`). Go duration, such as `90m`, that bounds one price download for `fbull backtest create` and one finance ingest. Symbols stored before the limit are kept. The broker refuses to start when it isn't a duration, isn't above zero, or is above `6h`, so a task ends well inside the 24 hours the `foreverbull` stream keeps its states |
| `TRADING_ENABLED` | `false` |
| `STOOQ_EXCHANGE` | Unset unless `broker.stooqExchange` is US. Only `US` is accepted, and case does not matter. Required when a download or `fbull trading run` uses Stooq. `US` requests the same symbols as before, such as `aapl.us`. Trading's price provider is the one stored on the backtest, not a chart value |
| `AUTH_ENABLED` | unset. Chart `broker.auth.enabled` is `false`. `fbenv` does not set it |
| `AUTH_ADMIN_USERNAME` | empty unless `broker.auth.adminUsername` is set |
| `AUTH_ADMIN_PASSWORD_FILE` | `/etc/foreverbull-admin/password`. The value is the path. Secret `foreverbull-admin` key `password` is optional and is not an environment variable |
| `AUTH_COOKIE_SECURE` | unset on local Kind (`false`). The chart sets `true` when `ingress.tls` is true, or when `broker.auth.cookieSecure` is true. The session cookie is then `__Host-fb_session` |
| `AUTH_TRUST_PROXY` | unset (`false`) unless `broker.auth.enabled` and `broker.auth.trustProxy` are both true. The client address is then the rightmost `X-Forwarded-For` hop that is not in `AUTH_TRUSTED_PROXIES` |
| `AUTH_TRUSTED_PROXIES` | unset unless trust is on. Then `broker.auth.trustedProxies`: comma-separated IPs or CIDRs of Traefik's in-cluster addresses, for example `10.42.0.0/16`. An entry that is neither stops the install. `0.0.0.0/0` and `::/0` are refused |
| `AUTH_PUBLIC_URL` | unset unless `broker.auth.enabled`. Then `broker.auth.publicURL`, or `https://ingress.host` when `ingress.tls` is true and the host is a DNS name, otherwise `http://ingress.host`. A cookie write without `Sec-Fetch-Site: same-origin` or `none` must send this `Origin` |
| `AUTH_GITHUB_CLIENT_ID` / `AUTH_GITHUB_CLIENT_SECRET` | unset unless `broker.auth.github.enabled`. Then Secret `broker.auth.github.existingSecret`, keys `clientIDKey` and `clientSecretKey` (default `client-id` and `client-secret`). Not chart values |
| `AUTH_GITHUB_REDIRECT_URL` | unset unless GitHub OAuth is enabled. Then `broker.auth.github.redirectURL`, such as `https://fb.example.com/api/auth/github/callback` |
| `AUTH_GITHUB_ALLOWED_ORGS` | unset unless `broker.auth.github.allowedOrgs` is set. GitHub login then asks for `read:org` and rejects an account that is not an active member of one of the comma-separated orgs |
| `TRADING_PROVIDER` | `alpaca` (`alpaca`, `saxo`, `ibkr`, or `ig`) |
| `TRADING_CURRENCY` | `USD` |
| `TRADING_ALLOW_LIVE_URL` | `false`. Does not enable deploy mode LIVE |
| `ALPACA_MARKETS_BASE_URL` | `https://paper-api.alpaca.markets` (paper) |
| `SAXO_BASE_URL` | `https://gateway.saxobank.com/sim/openapi` (simulation) |
| `IG_BASE_URL` | `https://demo-api.ig.com/gateway/deal` (demo) |
| `IBKR_BASE_URL` | `https://localhost:5000/v1/api` |
| `IBKR_ACCOUNT_MODE` | `paper` |
| Grafana `BROKER_URL` | `foreverbull:50055` |
| Grafana `GRAFANA_BROKER_TOKEN` | unset unless `grafana.brokerToken.existingSecret` is set. The key is `grafana.brokerToken.key` (default `token`). A `read` token minted out of band. The chart does not create the Secret or mint the token |
| Zipline `DATABASE_URL` | `postgres://foreverbull:$(POSTGRES_PASSWORD)@postgres:5432/foreverbull` |
| Zipline `STORAGE_ENDPOINT` | `minio:9000` |
| Zipline `STORAGE_ACCESS_KEY` / `STORAGE_SECRET_KEY` | From Secret `foreverbull-credentials`, or from the Secret named in `credentials.existingSecret` when that's set. Same keys as the broker |
| Zipline `STORAGE_SECURE` | `false` |

An existing install that downloads from Stooq needs `broker.stooqExchange=US` before its next Stooq download or `fbull trading run`. Add `--set broker.stooqExchange=US` to your `helm upgrade`. The symbols stay the same, such as `aapl.us`. Installs made with `fbenv` get this on the next `fbenv update`. An older `fbull` sends no price provider, so upgrade `fbull` before running `fbull trading run` against this broker.

Deploy mode LIVE is refused. Trading credentials are not chart values: optional Secret `foreverbull-trading` key `profiles.yaml` is mounted at `/etc/foreverbull/profiles.yaml` (`TRADING_PROFILES_FILE`). `fbenv create` and `fbenv update` apply `.foreverbull/trading-profiles.yaml` as that Secret when the file exists, and do not print it. The committed example is `deploy/trading-profiles.example.yaml`.

Zipline is reached by in-cluster Service `zipline:50055`. Service pods get
`BROKER_HOSTNAME`, `BROKER_PORT` (gRPC `50055`), and `LOGLEVEL`
(`internal/container` `Start`). They do not get `DATABASE_URL`,
`STORAGE_ENDPOINT`, or the MinIO keys. The worker does not read
`STORAGE_ENDPOINT`; the Zipline deployment sets it for ingest. A quantity
that is not a Kubernetes quantity, or a limit below its request, stops the
broker at startup. The broker has no HTTP listener.

A laptop reads a backtest result from the broker (`GetExecutionResult`).
It does not receive MinIO keys or `STORAGE_*` values. Zipline, inside the
cluster, still reads those variables from the credentials Secret. The
broker streams the result bytes and does not return a storage address.

Persistence is cluster PVCs (`persistence.*`). Historical Docker host binds
under `.foreverbull/{postgres,minio,nats}` are not used.

The broker keeps the `foreverbull` JetStream stream at 24 hours and
512 MiB and deletes `message_states` rows older than 24 hours (see
[internal/stream/README.md](../internal/stream/README.md#retention)).
Keep `persistence.nats.size` at the default 1Gi or more. With no
`max_file_store` set, NATS sizes its JetStream store from the free space
on the volume, and on a volume too small to reserve 512 MiB it refuses
the stream and the broker doesn't start.

On the first start after this upgrade the broker builds an index on
`message_states` (`CREATE INDEX CONCURRENTLY`, which doesn't block writes).
On a large table that build can outlast the broker's 120s `startupProbe`,
which isn't a chart value; build the index before the upgrade (see
[internal/stream/README.md](../internal/stream/README.md#retention)).

### Credentials

Postgres and MinIO credentials live in Secret `foreverbull-credentials` (keys
`postgres-password`, `minio-accessKey`, `minio-secretKey`). The broker also
reads optional key `openfigi-api-key` into `OPENFIGI_API_KEY`. The chart does
not generate that key and `values.yaml` does not carry it. When the key is
absent the pod still starts and OpenFIGI is called without an API key. On a
Kind cluster, `fbenv` copies `.foreverbull/openfigi-api-key` onto the Secret
when that file exists, and does not print it. Pods read them with
`secretKeyRef`; `POSTGRES_PASSWORD` is expanded into `POSTGRES_URL` and
`DATABASE_URL`. Leave `postgres.password`, `minio.accessKey`, and
`minio.secretKey` empty and the chart picks them:

- `credentials.allowDefaults=true` (local Kind; `fbenv` passes it
  explicitly): `foreverbull` and `minioadmin` / `minioadmin`, so host
  tools on `localhost` keep working. `expose.hostPort` is networking
  only: it publishes ports, is for local Kind only, and never selects
  these defaults on its own.
- Otherwise: a random password and MinIO secret key (access key
  `foreverbull`), generated on the first install and read back from the Secret
  on every upgrade.

A value you set wins. `postgres.password` and `minio.secretKey` must be
URL-safe (letters, digits and `-._~` are safe): the Postgres password is
expanded raw into `POSTGRES_URL`, and the chart now fails the install or
upgrade on any other character instead of rendering a broken DSN.

Generated credentials are not printed again, so read them back from the
Secret. Replace `<namespace>` with the Helm release namespace
(`foreverbull` on local Kind, your `--namespace` on a remote install):

```bash
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.postgres-password}' | base64 -d; echo
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.minio-accessKey}' | base64 -d; echo
kubectl get secret foreverbull-credentials -n <namespace> -o jsonpath='{.data.minio-secretKey}' | base64 -d; echo
```

Generated values stay stable across `helm upgrade`: the chart looks up
the existing Secret `foreverbull-credentials` in the release namespace
and reuses its values before generating new ones. That lookup only
works against a live cluster, so an offline `helm template` render
generates fresh values every time; do not apply such a render over a
live release, or the Secret would rotate while Postgres keeps the
password it was initialised with. Likewise, deleting Secret
`foreverbull-credentials` while the PVCs survive breaks auth: the next
upgrade generates fresh values that the already-initialised Postgres
does not know.

Set `credentials.existingSecret` to use a Secret you created instead
of `foreverbull-credentials`. The chart does not create it and does
not generate passwords. Leave `postgres.password`, `minio.accessKey`,
and `minio.secretKey` empty. If you set them too, the install stops.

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

🔒️ With or without `expose.hostPort`, a set `postgres.password=foreverbull`
or `minio.secretKey=minioadmin` stops the install unless
`credentials.allowDefaults=true` is set explicitly. A remote release
installed before this change needs the migration below, not a plain
upgrade.

## Authentication

`AUTH_ENABLED` defaults to false. An empty value is false. Helm and `fbenv`
do not set it. Chart `broker.auth.enabled` stays `false`. A fresh install is
the open broker: HTTP `8080`, gRPC `50055`, and session ports `27000`–`27015`
do not require a credential.

The first start with `AUTH_ENABLED=true` refuses to serve until
`AUTH_ADMIN_USERNAME` is set and, when that account has no password row,
`AUTH_ADMIN_PASSWORD_FILE` can be read. That boot assigns existing services,
backtests, and strategies to that admin, moves `service` and `backtest` onto
uuid primary keys, copies each MinIO ingestion object from the name key to
the id key, and then requires a credential on HTTP, broker gRPC, and those
session ports. A failed copy leaves the name primary key and the name object.
Rows are not deleted. A failed start serves nothing.

Snapshot Postgres and the MinIO ingestions prefix before that boot. Restoring
the snapshot is the rollback. An image rollback without it is not one.

The admin password is the file from Secret `foreverbull-admin`, key
`password`, mounted at `/etc/foreverbull-admin/password`, beside the profiles
mount rather than inside it. It is not an
environment variable, not a CLI flag, and not a key in
`.foreverbull/config.yaml`. The broker hashes the file and does not log the
file or the hash. `broker.auth.adminUsername` is the login, not the password.
`fbenv` does not create the Secret. Create it from a file outside the repo,
mode `0600`, before the enable boot. Replace `<namespace>` with the Helm
release namespace:

```bash
kubectl create secret generic foreverbull-admin \
  --namespace <namespace> \
  --from-file=password=./admin-password
```

Then set the chart values on an upgrade you run yourself. Do not pass the
password with `--set`:

```bash
helm upgrade foreverbull deploy/helm/foreverbull \
  --namespace <namespace> \
  --reuse-values \
  --set broker.auth.enabled=true \
  --set broker.auth.adminUsername=<login>
```

Roles stay in SQL. The chart has no role values.

With `broker.auth.enabled` true the chart sets `AUTH_PUBLIC_URL` from
`broker.auth.publicURL`, such as `https://fb.example.com`. Leave that empty
only when `ingress.host` is a DNS name: the chart then uses `https://` when
`ingress.tls` is true and `http://` otherwise. An empty host, `localhost`,
or any other name that is not a DNS name needs `broker.auth.publicURL`.
`ingress.host` is the dedicated gRPC name, so set `broker.auth.publicURL`
when the browser origin is a different host.

`AUTH_TRUST_PROXY` and `AUTH_TRUSTED_PROXIES` stay unset unless
`broker.auth.trustProxy` is true. Leave both off unless the broker is reached
through Traefik. Then set `broker.auth.trustedProxies` to Traefik's
in-cluster pod CIDR, for example `10.42.0.0/16` on many Kind and k3s
clusters. The client address is the rightmost `X-Forwarded-For` hop outside
that list. Trust with an empty list is refused, because the header would be
taken from any peer. `0.0.0.0/0` and `::/0` are refused.

GitHub login stays off unless `broker.auth.github.enabled` is true, which
requires `broker.auth.enabled`. Create the OAuth Secret yourself. The client
id and secret are not chart values. Default keys are `client-id` and
`client-secret`:

```bash
kubectl create secret generic foreverbull-github-oauth \
  --namespace <namespace> \
  --from-literal=client-id='<github-client-id>' \
  --from-literal=client-secret='<github-client-secret>'
```

`broker.auth.github.existingSecret` names that Secret.
`broker.auth.github.redirectURL` is required, such as
`https://fb.example.com/api/auth/github/callback`.
`broker.auth.github.allowedOrgs` is optional. When it is set, GitHub login
asks for `read:org` and rejects an account that is not an active member of
one of the comma-separated orgs.

A later start with `AUTH_ENABLED` false, after `owner_id` is `NOT NULL` on
`service`, `backtest`, or `strategy`, exits. Turning the flag off is not a
rollback.

On local Kind, host ports `5432`, `4222`, `9000`, and `3000` ignore role.
Sharing a backtest does not close them. A remote install with
`expose.hostPort=false` does not publish those ports, or the session range,
on the host. A remote broker that still publishes `8080` and `50055` stays
open until `AUTH_ENABLED=true` and the admin are set. An unset flag is not
"authentication was configured".

A service image does not receive a database URL, a storage endpoint, or the
MinIO root keys. Bars arrive on the worker request. NATS authenticates the
broker user from Secret `foreverbull-nats`. Service pods have no NATS user.
Their NetworkPolicy allows DNS (UDP and TCP 53) only to the pods selected by
`networkPolicy.dns` (default `k8s-app: kube-dns` in the namespace
`kube-system`) and the broker (gRPC and the session ports the worker dials).
It does not allow Postgres, MinIO, or NATS. Ingress allows TCP 50055 only
from broker pods. Those pods are labeled `app.kubernetes.io/name:
foreverbull`, `app.kubernetes.io/instance` for this release, and
`app.kubernetes.io/component: broker`. The component label is not part
of the Deployment selector, which cannot change on upgrade. A service
pod's name label is the service name, so a service named foreverbull is
not the broker. A service pod listens on that port and does not accept
other clients. A cluster that runs NodeLocal DNSCache does not use
those kube-dns pods.
Set `networkPolicy.dns.namespace` and `networkPolicy.dns.podLabels` to
the cache, or service pods and Grafana cannot resolve names. The Zipline
deployment is the platform image and still uses the database owner URL.
A command that names a backtest id is refused when its `owner_id` is not
the owner stored on that row.

Session secrets are kept in the broker process. Run one broker replica. A
second replica does not have the map and refuses a session it did not mint.

A token from `fbull login` ends 30 days after sign-in, or after 14 days
without use, whichever comes first. A token minted with `POST
/api/auth/tokens` has no expiry and lasts until it is revoked. Mint scope is
`read` or `write`. An omitted scope is `write`. A `read` token may call only
the read RPCs. `account rotate` replaces the password hash and revokes every
browser session and every token of that account, minted tokens included. It
has no current session to keep. A role downgrade and Sign out everywhere on
the account page revoke the same set. Behind
TLS the chart sets `AUTH_COOKIE_SECURE=true` when `ingress.tls` is true. The
session cookie name is then `__Host-fb_session`. Local Kind is plain HTTP,
so the chart leaves the flag unset.

`ingress.tls` defaults to false. Set it true, with `ingress.host` and
`ingress.clusterIssuer`, to publish broker gRPC through Traefik. Traefik
serves HTTP/2 on `ingress.entryPoint` (default `websecure`) for that host.
`ingress.host` must be a dedicated name, such as `grpc.example.com`, not the
web UI host, because the route matches every path.
cert-manager issues the certificate from the ClusterIssuer you name. The
nightly cluster already has an HTTP-01 Let's Encrypt issuer; this chart does
not create one. Traefik dials the broker as h2c, because the broker serves
plaintext gRPC. A missing host, a missing issuer, or a name that is not a
DNS name fails the install. The rendered objects are Certificate
`foreverbull-grpc` (Secret `foreverbull-grpc-tls`) and IngressRoute
`foreverbull-grpc`.

Broker gRPC inside the cluster is plaintext. Grafana dials
`foreverbull:50055` and its NetworkPolicy allows only that port and the same
DNS pods as service pods (`networkPolicy.dns`). A NodeLocal DNSCache cluster
needs the override described above.
`GRAFANA_BROKER_TOKEN` stays unset unless `grafana.brokerToken.existingSecret`
names a Secret you create. The key is `grafana.brokerToken.key`, default
`token`. Mint that token out of band from a dedicated editor account that no
person signs in with, with scope `read`
(`{"name":"grafana","scope":"read"}` on `POST /api/auth/tokens`). A token
minted from a person's account is revoked when that person rotates their
password, loses the editor role, or uses Sign out everywhere, and Grafana
then loses the broker. A token from a dedicated editor account sees only
that account's rows, not every row the way an admin-minted token does, so
Grafana dashboards may show less than before. The chart does not create the
Secret and does not mint the token. Do not publish `50055` or `8080` beyond
the cluster. A token on a path you do not trust can be read.

```bash
kubectl create secret generic foreverbull-grafana-broker \
  --namespace <namespace> \
  --from-literal=token='<read-token>'
```

Remote cluster, once Secret `foreverbull-admin`, the GitHub OAuth Secret, and
the Grafana token Secret exist:

```bash
helm upgrade foreverbull deploy/helm/foreverbull \
  --namespace <namespace> \
  --reuse-values \
  --set expose.hostPort=false \
  --set broker.auth.enabled=true \
  --set broker.auth.adminUsername=<login> \
  --set broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.trustProxy=true \
  --set-string 'broker.auth.trustedProxies=10.42.0.0/16\,10.43.0.0/16' \
  --set broker.auth.github.enabled=true \
  --set broker.auth.github.existingSecret=foreverbull-github-oauth \
  --set broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback \
  --set broker.auth.github.allowedOrgs=<org> \
  --set grafana.brokerToken.existingSecret=foreverbull-grafana-broker \
  --set ingress.tls=true \
  --set ingress.host=grpc.example.com \
  --set ingress.clusterIssuer=<issuer>
```

## Upgrading an existing remote install

Read this before the first upgrade of a remote release that was
installed before credentials moved into Secret `foreverbull-credentials`.
That release has Postgres data initialised with the old password, and
the Postgres image only applies `POSTGRES_PASSWORD` on first init, so
a generated random password in a new Secret would silently lock every
client out. The chart fails such an upgrade until the old credentials
are migrated:

1. On the first upgrade, store the old credentials in the Secret: set
   `postgres.password`, `minio.accessKey`, and `minio.secretKey` to the
   values the existing install actually uses (before this change, the
   chart defaults `foreverbull` and `minioadmin` / `minioadmin`), and
   add `credentials.allowDefaults=true` when those are the public
   defaults. Upgrade with Helm directly, for example:

   ```bash
   helm upgrade --install foreverbull deploy/helm/foreverbull \
     --namespace <namespace> \
     --create-namespace \
     --set expose.hostPort=false \
     --set postgres.password='<old-postgres-password>' \
     --set minio.accessKey='<old-minio-access-key>' \
     --set minio.secretKey='<old-minio-secret-key>' \
     --set credentials.allowDefaults=true
   ```

2. Confirm the workloads are healthy and that Secret
   `foreverbull-credentials` in that namespace now holds those values
   (read them back with the `kubectl get secret` commands above).
3. Rotate the password inside Postgres afterwards, while the old
   password still works, and choose a new URL-safe password:

   ```bash
   kubectl exec -n <namespace> deploy/postgres -- \
     psql -U foreverbull -d foreverbull \
     -c "ALTER USER foreverbull WITH PASSWORD '<new-url-safe-password>'"
   ```

4. Upgrade again with `postgres.password` set to that new password
   (and a new URL-safe `minio.secretKey` if you rotate MinIO too), this
   time without `credentials.allowDefaults=true`, so the Secret and
   Postgres agree and no public default remains.

Always install and upgrade with Helm directly. Never apply
`helm template` output to a live release for credentials: offline
renders cannot look up the existing Secret and generate a new random
password on every render.

## Cluster config

Users pick `cluster: local` (default) or `remote`. `fbenv use` writes the
project file.

| File | Role |
| --- | --- |
| `deploy/cluster-config.example.yaml` | Canonical keys and defaults |
| `.foreverbull/config.yaml` | Project config (cwd; do not commit) |
| `~/.foreverbull/config.yaml` | Optional user override |
| `FOREVERBULL_CONFIG` | Explicit path; wins over the files above |
| `FOREVERBULL_BROKER_ADDRESS` | Runtime broker `host:port`; highest priority |

Merge order (later wins): built-in defaults → user → project → `FOREVERBULL_CONFIG`.

Required keys (see the example file):

| Key | Default | Meaning |
| --- | --- | --- |
| `cluster` | `local` | `local` or `remote` |
| `namespace` | `foreverbull` | Helm namespace for local; remote fallback |
| `kind.name` | `foreverbull` | Kind cluster name |
| `kind.config` | `deploy/kind/cluster.yaml` | Kind config path |
| `remote.kubeconfig` | empty | Empty → `KUBECONFIG` or `~/.kube/config` |
| `remote.context` | empty | Empty → current-context |
| `remote.namespace` | empty | Empty → `namespace` |
| `remote.broker_address` | empty | Required when `cluster=remote` (`host:port`) |

## Kind

Local default is a Kind cluster named `foreverbull`. The node image is **not**
pinned; Kind uses its default Kubernetes version. `extraPortMappings` in
`deploy/kind/cluster.yaml` are 1:1 with the host ports above and are fixed at
create time — delete and recreate the cluster to change them. Each mapping
listens on `127.0.0.1` only, so only this machine can reach those ports.
A cluster created before this change still listens on every network
interface until you recreate it, which deletes its backtests and bars
([Recreate the Kind cluster](../README.md#recreate-the-kind-cluster)).

Create, image load, and Helm install are idempotent (safe to re-run). Taskfile
wrappers: `task kind:create`, `task kind:load`, `task helm:install`.

## Commands

Chart path: `deploy/helm/foreverbull`. Release name: `foreverbull`. Namespace
comes from the Helm release (`--namespace`, default `foreverbull`).

### Local (default)

CLI (from `client/` after `uv sync`):

```bash
VERSION=local uv run fbenv create   # workloads stay stopped
uv run fbenv start
```

Without `VERSION`, a local `fbenv create` pulls `ghcr.io/lhjnilsson/{foreverbull,zipline,fb-grafana}:latest` and stops before installing anything when one is missing. That promise is local-Kind only: on a remote cluster this host does not pull the images, so Helm can create or update the release first and the remote nodes can then fail to pull, leaving pods in `ImagePullBackOff`. A remote `fbenv update` therefore watches the rollout after Helm runs, for at most two minutes. When a pod of the current rollout waits on a failed pull, it exits non-zero with one error line naming the service and the image; `--verbose` adds the Kubernetes reason and the cluster's own error. When that wait ends with the rollout still unfinished, `fbenv update` exits non-zero. The message names the namespace and the deployment, says the rollout may still be in progress, and says to run `fbenv status`; it does not mean the rollout failed or was rolled back. If kubectl fails while watching, the update exits non-zero and prints kubectl's own error unchanged. A cancel during that watch exits non-zero and says the watch was canceled, that the rollout may still be in progress, and to run `fbenv status`. A cancel before the watch, including a local update, exits non-zero and says the update was canceled and to run `fbenv update` again. None of these print the status table. `VERSION=local` uses the `:local` images built from this checkout; `fbenv` refuses any other `VERSION`.

From the repository root, `task kind:redeploy` does the local rebuild in one step. It builds the `:local` images, deletes the Kind cluster `foreverbull` when it exists, installs the chart, and starts the workloads. The purge also removes `client/.foreverbull` data other than `config.yaml`.

Equivalent by hand:

```bash
# 1. Create the Kind cluster (or: task kind:create)
kind create cluster --name foreverbull --config deploy/kind/cluster.yaml

# 2. Load images tagged VERSION (default local). Or: task kind:load
#    Build first if the images are not on the Docker host:
#      task build:docker
#      task client:docker:zipline
#      task grafana:build:docker
VERSION=local ./deploy/kind/load-images.sh

# 3. Install the chart (or: task helm:install)
helm upgrade --install foreverbull deploy/helm/foreverbull \
  --namespace foreverbull \
  --create-namespace \
  --kube-context kind-foreverbull \
  --set expose.hostPort=true \
  --set credentials.allowDefaults=true \
  --set global.imageRepository=lhjnilsson \
  --set global.imageTag=local \
  --set broker.logLevel=debug
```

`load-images.sh` loads `ghcr.io/lhjnilsson/foreverbull`, `ghcr.io/lhjnilsson/zipline`, and
`ghcr.io/lhjnilsson/fb-grafana` at `$VERSION` (or `local`) into the Kind node. Postgres,
NATS, and Minio are pulled by the node on first pod start (or use images already
cached on the Docker host).

Host checks after install: `localhost:5432`, `4222`, `9000`, `50055`, `8080`, `3000`,
and `27000`–`27015`. Python `fbull` keeps using `localhost:50055` unless
`FOREVERBULL_BROKER_ADDRESS` is set.

Teardown:

```bash
uv run fbenv stop --remove --purge
# or:
helm uninstall foreverbull --namespace foreverbull
kind delete cluster --name foreverbull
```

### Remote

CLI:

```bash
uv run fbenv use remote \
  --kubeconfig /path/to/kubeconfig \
  --context my-context \
  --namespace my-namespace \
  --broker-address grpc.example.com:443
uv run fbenv create
uv run fbenv start
```

`grpc.example.com` is `ingress.host`, and the chart is installed with
`ingress.tls=true`. `fbull` dials that name with TLS. A remote
`host:50055` is plaintext and is refused. The other way to reach the
broker is `kubectl port-forward` of the broker Service to
`localhost:50055`, which stays plaintext because it is loopback.

Or install the chart against a real cluster:

```bash
helm upgrade --install foreverbull deploy/helm/foreverbull \
  --kubeconfig /path/to/kubeconfig \
  --kube-context my-context \
  --namespace my-namespace \
  --create-namespace \
  --set expose.hostPort=false
```

Set `cluster: remote` and `remote.broker_address` to `<ingress.host>:443`
(or `FOREVERBULL_BROKER_ADDRESS`) with `ingress.tls=true`. Do not pass
Alpaca keys as chart values. A `kubectl port-forward` to
`localhost:50055` is the plaintext alternative.

Override defaults with `--set` or `-f my-values.yaml`. Check the chart without
a cluster:

```bash
helm lint deploy/helm/foreverbull
helm template foreverbull deploy/helm/foreverbull --namespace foreverbull
bash deploy/helm/check-chart.sh
```

`check-chart.sh` lints, templates with and without `expose.hostPort`, and
asserts the render has ServiceAccount/Role/RoleBinding, does not mention
`/var/run/docker.sock`, and keeps the broker, Zipline, Grafana, Postgres,
NATS, and MinIO containers non-root (see [Container security](#container-security)).

## Helm value keys

One chart, these keys. Match `values.yaml`.

```yaml
global:
  imageRepository: lhjnilsson  # fbenv passes its IMAGE_REPOSITORY here
  imageTag: latest          # fbenv sets the client version, or local
  imagePullPolicy: IfNotPresent       # postgres/nats/minio
  appImagePullPolicy: Always           # broker/zipline/grafana; Always for floating latest

images:
  postgres:
    repository: postgres
    tag: 13.3-alpine
  nats:
    repository: nats
    tag: 2.10-alpine
  minio:
    repository: pgsty/silo
    tag: RELEASE.2026-09-16T00-00-00Z
  broker:
    repository: foreverbull  # short name → global.imageRepository/foreverbull
    tag: ""                 # empty → global.imageTag
  zipline:
    repository: zipline
    tag: ""
  grafana:
    repository: fb-grafana
    tag: ""

expose:
  hostPort: false           # local CLI sets true; remote leaves false

persistence:
  enabled: true
  postgres:
    size: 8Gi
    path: /pgdata
  nats:
    size: 1Gi
    path: /var/lib/nats/data
  minio:
    size: 8Gi
    path: /data

credentials:
  allowDefaults: false      # fbenv sets true for local Kind; else throwaway only
  existingSecret: ""        # empty: the chart creates foreverbull-credentials

postgres:
  user: foreverbull
  password: ""              # empty → see Credentials
  database: foreverbull
  port: 5432

nats:
  port: 4222
  monitorPort: 8222
  jetstream: true           # command: -js -sd /var/lib/nats/data -m 8222

minio:
  port: 9000
  consolePort: 9001
  accessKey: ""             # empty → see Credentials
  secretKey: ""
  command: 'server --console-address ":9001" /data'

broker:
  services:
    start:
      enabled: false      # SERVICES_START_ENABLED
    maxRunning: 8         # SERVICE_POD_MAX_RUNNING, whole number from 1 to 64
    pullPolicy: ""        # SERVICE_POD_PULL_POLICY; empty keeps the default. Always, IfNotPresent, or Never
    resources:
      requests:
        cpu: 100m         # SERVICE_POD_CPU_REQUEST
        memory: 256Mi     # SERVICE_POD_MEMORY_REQUEST
      limits:
        cpu: "1"          # SERVICE_POD_CPU_LIMIT
        memory: 1Gi       # SERVICE_POD_MEMORY_LIMIT
        ephemeralStorage: 1Gi
  grpcPort: 50055
  backtestPortStart: 27000
  backtestPortEnd: 27015
  logLevel: warning
  serverAddress: foreverbull
  ziplineServiceName: zipline   # ZIPLINE_CONTAINER_NAME
  trading:
    enabled: false          # TRADING_ENABLED; never default true
    provider: alpaca        # TRADING_PROVIDER: alpaca, saxo, ibkr, or ig
    currency: USD           # TRADING_CURRENCY
    allowLiveURL: false     # TRADING_ALLOW_LIVE_URL; does not unlock mode LIVE
    listingsFile: ""        # TRADING_LISTINGS_FILE; empty uses the embedded sample
    alpaca:
      baseUrl: https://paper-api.alpaca.markets
      apiKey: ""            # ALPACA_MARKETS_API_KEY; no keys in the chart
      apiSecret: ""         # ALPACA_MARKETS_API_SECRET; no secrets in the chart
    saxo:
      baseUrl: https://gateway.saxobank.com/sim/openapi
      accessToken: ""       # SAXO_ACCESS_TOKEN; no tokens in the chart
      accountKey: ""        # SAXO_ACCOUNT_KEY; empty uses the client default account
    ig:
      baseUrl: https://demo-api.ig.com/gateway/deal
      apiKey: ""            # IG_API_KEY; no keys in the chart
      identifier: ""        # IG_IDENTIFIER; empty
      password: ""          # IG_PASSWORD; no passwords in the chart
    ibkr:
      baseUrl: https://localhost:5000/v1/api
      accountId: ""         # IBKR_ACCOUNT_ID; required when provider is ibkr
      accountMode: paper    # IBKR_ACCOUNT_MODE; account mode live is refused unless allowLiveURL. That flag does not unlock deploy mode LIVE.
      accessToken: ""       # IBKR_ACCESS_TOKEN; no tokens in the chart
  auth:
    enabled: false          # AUTH_ENABLED; fbenv leaves this false
    adminUsername: ""       # AUTH_ADMIN_USERNAME; not the password
    publicURL: ""           # AUTH_PUBLIC_URL; empty derives from ingress.host when that is a DNS name
    trustProxy: false       # AUTH_TRUST_PROXY; true requires trustedProxies
    trustedProxies: ""      # AUTH_TRUSTED_PROXIES; Traefik pod CIDR, for example 10.42.0.0/16
    github:
      enabled: false        # requires auth.enabled; client id and secret stay in existingSecret
      existingSecret: ""
      clientIDKey: client-id
      clientSecretKey: client-secret
      redirectURL: ""       # AUTH_GITHUB_REDIRECT_URL
      allowedOrgs: ""       # AUTH_GITHUB_ALLOWED_ORGS; empty skips the org check

zipline:
  grpcPort: 50055

grafana:
  port: 3000
  brokerUrl: foreverbull:50055
  url: http://localhost:3000  # GRAFANA_URL on the broker; Kind host port
  webUrl: ""  # FOREVERBULL_WEB_URL on Grafana; empty hides the links
  brokerToken:
    existingSecret: ""      # GRAFANA_BROKER_TOKEN; empty leaves the variable unset
    key: token

serviceAccount:
  create: true
  name: foreverbull
  servicePods:
    create: true          # absent on an old release still defaults to true
    name: foreverbull-service

rbac:
  create: true

networkPolicy:
  dns:
    namespace: kube-system
    podLabels:
      k8s-app: kube-dns   # NodeLocal DNSCache clusters must override this
```

`replicaCount` is `1`. `global.imagePullPolicy` (postgres/nats/minio) is `IfNotPresent`. `global.appImagePullPolicy` (broker/zipline/grafana) is `Always` for the floating `latest` channel (nightlies must re-pull); `fbenv` sets `IfNotPresent` when `VERSION=local`. `resources.*`
are modest CPU/memory requests for a local Kind node (limits omitted).

Workload object names (Deployment + Service): `postgres`, `nats`, `minio`,
`zipline`, `foreverbull`, `grafana`.

NATS, Minio, and Postgres keep the commands, credentials, and volume paths
above. Grafana gets `BROKER_URL` from `grafana.brokerUrl`. The broker gets `GRAFANA_URL`
from `grafana.url` for `GetExperiment` deep links. CLI on the laptop still
defaults to `http://localhost:3000`; remote installs should set `grafana.url`
to the public Grafana origin. Grafana gets `FOREVERBULL_WEB_URL` from
`grafana.webUrl` (default empty). That origin is what "Open in foreverbull"
uses: `/backtests/{name}` on the execution dashboard when a backtest is
selected, and `/backtests` otherwise, including the overview dashboard.
`fbenv` sets `grafana.webUrl` from `FOREVERBULL_BROKER_URL` when that is set,
otherwise `http://localhost:8080` on local Kind and `remote.broker_url` on
remote. An empty value hides the links; an unusable one stops Grafana from
starting. Do not put credentials or a `$` in `grafana.webUrl`.

## 🔒️ Container security

Broker, Zipline, Grafana, Postgres, NATS, and MinIO (Silo) run as a
non-root user. The pod and the container set `runAsNonRoot`,
`seccompProfile: RuntimeDefault`, and `allowPrivilegeEscalation: false`.
The container drops every capability (`ALL`).

| Workload | Image user | Chart `runAsUser` | `runAsGroup` | `fsGroup` |
| --- | --- | --- | --- | --- |
| Broker | `foreverbull` in `docker/Dockerfile` | `10001` | | |
| Zipline | `foreverbull` in `client/zipline/Dockerfile` | `10001` | | |
| Grafana | uid `472` in `grafana/Dockerfile` (Grafana OSS) | `472` | | `472` |
| Postgres | `postgres` uid `70` in `postgres:13.3-alpine` | `70` | `70` | `70` |
| NATS | starts as root in `nats:2.10-alpine` | `1000` | | `1000` |
| MinIO | starts as root in `pgsty/silo` | `1000` | | `1000` |

Grafana also keeps `fsGroup: 472`. The chart uid has to match the image
user. A mismatch runs the process as an account that does not own the
files the image copied for that user.

Postgres runs as uid and gid `70`, the `postgres` account in the alpine
image. The volume stays mounted at `persistence.postgres.path` (`/pgdata`).
The alpine entrypoint skips `chown` when it already runs as uid `70`.
`fsGroup: 70` makes a fresh volume group-writable, and Postgres refuses
group write on the data directory, so a new cluster stores `PGDATA` in a
`data` subdirectory of that mount. A volume that already has `PG_VERSION`
at the mount keeps that directory.

NATS runs as uid `1000` with `fsGroup: 1000`. JetStream writes
`store_dir` at `persistence.nats.path` (`/var/lib/nats/data`). The config
Secret is mounted read-only at `/etc/nats`.

MinIO (Silo) runs as uid `1000` with `fsGroup: 1000`. The pinned image
sets `HOME=/tmp` and writes `/data`.

Local Kind (`fbenv`, `expose.hostPort=true`) renders this same template.
The broker host ports are `50055`, `8080`, and `27000`–`27015`. Grafana's
host port is `3000`. Zipline has no host port. Postgres, NATS, and MinIO
publish `5432`, `4222`, and `9000`. All of those are above 1024, so the
non-root process can bind them. `fbenv` installs this chart with
`expose.hostPort=true` and leaves the security context in the template.

Strategy-worker pods are not in the chart. The broker creates them from
`internal/container` using the image a strategy version names, and that
image may still start as root.

Images published from `main` carry a keyless Cosign signature, plus a
BuildKit SBOM and provenance attestation, on the multi-arch index.
`fbenv` does not check the signature. The commands are in
[Published images](../SECURITY.md#published-images).

## Broker RBAC

The broker ServiceAccount (`serviceAccount.name`) needs a Role in the install
namespace so `internal/container` can get, list, create, and delete pods.
Scope is **that namespace only**. The Role does not grant `watch`,
`pods/log`, `pods/status`, or `services`.

```yaml
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "create", "delete"]
```

Service pods use ServiceAccount `serviceAccount.servicePods.name`
(`foreverbull-service`). `automountServiceAccountToken` is false, and no
Role or RoleBinding is created for that account. `RestartPolicy` is `Never`.
Each pod's requests and limits come from `broker.services.resources`. When
`POD_NAME` and `POD_UID` are both set, the pod's ownerReference is the broker
pod. `EnableServiceLinks` is false.

Worker pods: labels `platform=foreverbull`, `type=service`,
`app.kubernetes.io/name=<name>`. No docker.sock volume on the broker pod.
