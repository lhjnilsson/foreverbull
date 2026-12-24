#!/usr/bin/env bash
# Lint and template the platform chart. Does not talk to a cluster.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHART="${HELM_CHART:-${SCRIPT_DIR}/foreverbull}"
RELEASE="${HELM_RELEASE:-foreverbull}"
NAMESPACE="${HELM_NAMESPACE:-foreverbull}"

if ! command -v helm >/dev/null 2>&1; then
  echo "helm is not installed. https://helm.sh/docs/intro/install/" >&2
  exit 1
fi

if [[ ! -f "${CHART}/Chart.yaml" ]]; then
  echo "Helm chart not found: ${CHART}" >&2
  exit 1
fi

helm lint "${CHART}"

rendered="$(mktemp)"
trap 'rm -f "${rendered}"' EXIT
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" > "${rendered}"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set expose.hostPort=true >> "${rendered}"
# An installed release from before httpPort has no value. reuse-values must still render 8080.
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set expose.hostPort=true --set broker.httpPort=null >> "${rendered}"

# The three app images share global.imageRepository; third-party images do not.
for app_image in foreverbull zipline fb-grafana; do
  if ! grep -q "image: ghcr.io/lhjnilsson/${app_image}:" "${rendered}"; then
    echo "rendered chart must default ${app_image} to the ghcr.io/lhjnilsson repository" >&2
    exit 1
  fi
done

# Default imageTag is latest → app images must Always-pull (nightlies must not stick).
# Three app Deployments × three template passes appended above → expect >= 3.
always_count="$(grep -c "imagePullPolicy: Always" "${rendered}" || true)"
if [[ "${always_count}" -lt 3 ]]; then
  echo "expected >=3 imagePullPolicy Always for broker/zipline/grafana (floating latest), got ${always_count}" >&2
  exit 1
fi

prefixed="$(mktemp)"
trap 'rm -f "${rendered}" "${prefixed}"' EXIT
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set global.imageRepository=example.invalid/fb > "${prefixed}"
for app_image in foreverbull zipline fb-grafana; do
  if ! grep -q "image: example.invalid/fb/${app_image}:" "${prefixed}"; then
    echo "rendered chart must put ${app_image} under global.imageRepository" >&2
    exit 1
  fi
done

# sha-<shortsha> is an immutable registry tag and must stay tag syntax.
# sha256:<64 hex> is a digest pin (repository@sha256:…), per image.
sha_tag_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set global.imageTag=sha-abcdef1 > "${sha_tag_render}"
if ! grep -q "image: ghcr.io/lhjnilsson/foreverbull:sha-abcdef1" "${sha_tag_render}"; then
  echo "a sha- tag must stay repository:tag" >&2
  rm -f "${sha_tag_render}"
  exit 1
fi
rm -f "${sha_tag_render}"

pin_a="$(printf 'a%.0s' {1..64})"
pin_b="$(printf 'b%.0s' {1..64})"
pin_c="$(printf 'c%.0s' {1..64})"
digest_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set global.imageRepository=ghcr.io/example \
  --set-string "images.broker.tag=sha256:${pin_a}" \
  --set-string "images.zipline.tag=sha256:${pin_b}" \
  --set-string "images.grafana.tag=sha256:${pin_c}" > "${digest_render}"
for pinned in \
  "image: ghcr.io/example/foreverbull@sha256:${pin_a}" \
  "image: ghcr.io/example/zipline@sha256:${pin_b}" \
  "image: ghcr.io/example/fb-grafana@sha256:${pin_c}" \
  "image: postgres:13.3-alpine"
do
  if ! grep -Fq "${pinned}" "${digest_render}"; then
    echo "rendered chart missing digest pin: ${pinned}" >&2
    rm -f "${digest_render}"
    exit 1
  fi
done
for tagged in \
  "image: ghcr.io/example/foreverbull:" \
  "image: ghcr.io/example/zipline:" \
  "image: ghcr.io/example/fb-grafana:"
do
  if grep -Fq "${tagged}" "${digest_render}"; then
    echo "digest pin must not also render a tag: ${tagged}" >&2
    rm -f "${digest_render}"
    exit 1
  fi
done
rm -f "${digest_render}"

if grep -F '/var/run/docker.sock' "${rendered}"; then
  echo "chart must not mount /var/run/docker.sock" >&2
  exit 1
fi

for kind in ServiceAccount Role RoleBinding; do
  if ! grep -q "^kind: ${kind}$" "${rendered}"; then
    echo "rendered chart is missing ${kind}" >&2
    exit 1
  fi
done

if ! grep -q 'name: GRAFANA_URL' "${rendered}"; then
  echo "broker must set GRAFANA_URL" >&2
  exit 1
fi

if ! grep -q 'name: FOREVERBULL_WEB_URL' "${rendered}"; then
  echo "grafana must set FOREVERBULL_WEB_URL" >&2
  exit 1
fi

if ! grep -A1 'name: FOREVERBULL_WEB_URL' "${rendered}" | grep -q 'value: ""'; then
  echo "FOREVERBULL_WEB_URL must default to empty" >&2
  exit 1
fi

broker_manifest="$(mktemp)"
trap 'rm -f "${rendered}" "${prefixed}" "${broker_manifest}"' EXIT
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: Deployment(\n|$)/ && doc ~ /(^|\n)  name: foreverbull(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${rendered}" > "${broker_manifest}"

if [[ ! -s "${broker_manifest}" ]]; then
  echo "rendered chart is missing the broker Deployment" >&2
  exit 1
fi

if grep -q 'name: AUTH_ENABLED' "${broker_manifest}"; then
  echo "default broker manifest must not set AUTH_ENABLED" >&2
  exit 1
fi

for env_name in AUTH_PUBLIC_URL AUTH_TRUST_PROXY AUTH_TRUSTED_PROXIES \
  AUTH_GITHUB_CLIENT_ID AUTH_GITHUB_CLIENT_SECRET AUTH_GITHUB_REDIRECT_URL \
  AUTH_GITHUB_ALLOWED_ORGS GRAFANA_BROKER_TOKEN; do
  if grep -q "name: ${env_name}" "${rendered}"; then
    echo "default chart must not set ${env_name}" >&2
    exit 1
  fi
done

if grep -q 'name: STOOQ_EXCHANGE' "${broker_manifest}"; then
  echo "default broker manifest must not set STOOQ_EXCHANGE" >&2
  exit 1
fi

for forbidden in \
  ALPACA_MARKETS_API_KEY \
  SAXO_ACCESS_TOKEN \
  IG_PASSWORD \
  IBKR_ACCESS_TOKEN \
  api.alpaca.markets
do
  if grep -F "${forbidden}" "${broker_manifest}"; then
    echo "broker manifest must not contain ${forbidden}" >&2
    exit 1
  fi
done

# The broker has no default for these and stops at startup without them.
for env_name in POSTGRES_URL NATS_URL MINIO_URL MINIO_ACCESS_KEY MINIO_SECRET MINIO_SECURE; do
  if ! grep -qE "^ +- name: ${env_name}$" "${broker_manifest}"; then
    echo "broker must set ${env_name}" >&2
    exit 1
  fi
done

# Boolean settings accept only true/false/1/0; anything else stops the pod.
for env_name in TRADING_ENABLED SERVICES_START_ENABLED AUTH_ENABLED AUTH_COOKIE_SECURE AUTH_TRUST_PROXY MINIO_SECURE; do
  if grep -A1 -E "^ +- name: ${env_name}$" "${rendered}" | grep -E '^ +value:' | grep -vqE '^ +value: "(true|false)"$'; then
    echo "${env_name} must render as \"true\" or \"false\"" >&2
    exit 1
  fi
done

if ! grep -A1 -E '^ +- name: SERVICES_START_ENABLED$' "${broker_manifest}" | grep -q 'value: "false"'; then
  echo "default broker must set SERVICES_START_ENABLED=false" >&2
  exit 1
fi
enabled_render="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set broker.services.start.enabled=true)"
if ! grep -A1 -E '^ +- name: SERVICES_START_ENABLED$' <<< "${enabled_render}" | grep -q 'value: "true"'; then
  echo "broker.services.start.enabled=true must render SERVICES_START_ENABLED=true" >&2
  exit 1
fi

if ! grep -A1 -E '^ +- name: SERVICE_POD_MAX_RUNNING$' "${broker_manifest}" | grep -q 'value: "8"'; then
  echo "default broker must set SERVICE_POD_MAX_RUNNING=8" >&2
  exit 1
fi
cap_render="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set broker.services.maxRunning=3)"
if ! grep -A1 -E '^ +- name: SERVICE_POD_MAX_RUNNING$' <<< "${cap_render}" | grep -q 'value: "3"'; then
  echo "broker.services.maxRunning=3 must render SERVICE_POD_MAX_RUNNING=3" >&2
  exit 1
fi
unset_cap="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set broker.services.maxRunning=null)"
if ! grep -A1 -E '^ +- name: SERVICE_POD_MAX_RUNNING$' <<< "${unset_cap}" | grep -q 'value: "8"'; then
  echo "a missing broker.services.maxRunning must render SERVICE_POD_MAX_RUNNING=8" >&2
  exit 1
fi
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set broker.services.maxRunning=8.5 2>&1)"; then
  echo "chart must refuse broker.services.maxRunning=8.5" >&2
  exit 1
fi
if ! grep -Fq 'broker.services.maxRunning must be a whole number from 1 to 64' <<< "${output}" || ! grep -Fq '8.5' <<< "${output}"; then
  echo "refusal of 8.5 must name the value" >&2
  echo "${output}" >&2
  exit 1
fi

if grep -q 'SERVICE_POD_PULL_POLICY' "${broker_manifest}"; then
  echo "default broker must leave SERVICE_POD_PULL_POLICY unset" >&2
  exit 1
fi
pull_render="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set-string broker.services.pullPolicy=IfNotPresent)"
if ! grep -A1 -E '^ +- name: SERVICE_POD_PULL_POLICY$' <<< "${pull_render}" | grep -q 'value: "IfNotPresent"'; then
  echo "broker.services.pullPolicy=IfNotPresent must render SERVICE_POD_PULL_POLICY=IfNotPresent" >&2
  exit 1
fi
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set-string broker.services.pullPolicy=Sometimes 2>&1)"; then
  echo "chart must refuse broker.services.pullPolicy=Sometimes" >&2
  exit 1
fi
if ! grep -Fq 'broker.services.pullPolicy must be Always, IfNotPresent, or Never, got "Sometimes"' <<< "${output}"; then
  echo "refusal of Sometimes must name the value" >&2
  echo "${output}" >&2
  exit 1
fi

for case in 'broker.trading.enabled=yes|broker.trading.enabled must be true or false, got "yes"' \
  'broker.services.start.enabled=yes|broker.services.start.enabled must be true or false, got "yes"' \
  'broker.services.maxRunning=0|broker.services.maxRunning must be a whole number from 1 to 64, got "0"' \
  'broker.services.maxRunning=65|broker.services.maxRunning must be a whole number from 1 to 64, got "65"' \
  'broker.services.maxRunning=nope|broker.services.maxRunning must be a whole number from 1 to 64, got "nope"' \
  'broker.logLevel=verbose|broker.logLevel must be debug, info, warning, or error, got "verbose"' \
  'broker.stooqExchange=nasdaq|broker.stooqExchange must be US, got "nasdaq"' \
  'broker.stooqExchange=L|broker.stooqExchange must be US, got "L"' \
  'broker.stooqExchange=DE|broker.stooqExchange must be US, got "DE"' \
  'broker.stooqExchange=UK|broker.stooqExchange must be US, got "UK"'; do
  setting="${case%%|*}"
  message="${case#*|}"
  if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set-string "${setting}" 2>&1)"; then
    echo "chart must refuse ${setting}" >&2
    exit 1
  fi
  if ! grep -Fq "${message}" <<< "${output}"; then
    echo "refusal of ${setting} must say: ${message}" >&2
    exit 1
  fi
done

us_render="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set-string broker.stooqExchange=US)"
if ! grep -A1 -E '^ +- name: STOOQ_EXCHANGE$' <<< "${us_render}" | grep -qE '^ +value: "US"$'; then
  echo "broker.stooqExchange=US must render STOOQ_EXCHANGE=US" >&2
  exit 1
fi

us_lower="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set-string broker.stooqExchange=us)"
if ! grep -A1 -E '^ +- name: STOOQ_EXCHANGE$' <<< "${us_lower}" | grep -qE '^ +value: "us"$'; then
  echo "broker.stooqExchange=us must render STOOQ_EXCHANGE=us" >&2
  exit 1
fi

# Credentials come from Secret foreverbull-credentials, never a plain env value.
for env_name in POSTGRES_PASSWORD MINIO_ROOT_PASSWORD MINIO_SECRET; do
  if grep -A1 -E "^ +- name: ${env_name}$" "${rendered}" | grep -qE '^ +value:'; then
    echo "${env_name} must come from a secretKeyRef, not a plain value" >&2
    exit 1
  fi
done

# Two brokers would both mark an interrupted service check ERROR.
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set replicaCount=2 2>&1)"; then
  echo "chart must refuse replicaCount greater than 1" >&2
  exit 1
fi
if ! grep -Fq 'replicaCount must be 0 or 1' <<< "${output}"; then
  echo "replicaCount refusal must name the single-broker sweep" >&2
  echo "${output}" >&2
  exit 1
fi
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set replicaCount=0 >/dev/null

# hostPort is networking only: the public defaults must stop the
# install with or without it, unless allowDefaults is explicit.
for hostport in false true; do
  for default_value in postgres.password=foreverbull minio.secretKey=minioadmin; do
    if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set "expose.hostPort=${hostport}" --set "${default_value}" 2>&1)"; then
      echo "chart must refuse ${default_value} with expose.hostPort=${hostport}" >&2
      exit 1
    fi
    if ! grep -Fq 'credentials.allowDefaults=true' <<< "${output}"; then
      echo "refusal of ${default_value} must name credentials.allowDefaults=true" >&2
      exit 1
    fi
  done
done
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set postgres.password=foreverbull --set minio.secretKey=minioadmin --set credentials.allowDefaults=true >/dev/null

# A set password is expanded raw into POSTGRES_URL/DATABASE_URL, so a
# value that is not URL-safe must stop the install with this message.
for case in 'postgres.password|postgres.password=p@ss/word' 'minio.secretKey|minio.secretKey=p@ss:word'; do
  key="${case%%|*}"
  setting="${case#*|}"
  if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set "${setting}" 2>&1)"; then
    echo "chart must refuse non-URL-safe ${key}" >&2
    exit 1
  fi
  if ! grep -Fq "${key} must be URL-safe (letters, digits and -._~ are safe)" <<< "${output}"; then
    echo "chart must explain ${key} must be URL-safe, got: ${output}" >&2
    exit 1
  fi
done
# URL-safe set values render.
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set 'postgres.password=S3cure.pass_word-1~x' --set 'minio.secretKey=S3cure.pass_word-1~x' >/dev/null

# credentials.existingSecret: pods read that Secret, the chart does not
# render foreverbull-credentials, and it does not generate values.
# A missing Secret is left for the pod (no lookup at render time).
existing_name="platform-credentials"
existing_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set "credentials.existingSecret=${existing_name}" > "${existing_render}"
if grep -q 'name: foreverbull-credentials' "${existing_render}"; then
  echo "existingSecret must not render or reference Secret foreverbull-credentials" >&2
  exit 1
fi
if awk '
  function flush() {
    if (doc ~ /(^|\n)kind: Secret(\n|$)/ && doc ~ /(^|\n)  name: platform-credentials(\n|$)/) {
      found = 1
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush(); if (found) exit 0; exit 1 }
' "${existing_render}"; then
  echo "existingSecret must not render a Secret; the operator creates it" >&2
  exit 1
fi
awk -v secret="${existing_name}" '
  {
    if ($1 == "key:" && ($2 == "postgres-password" || $2 == "minio-accessKey" || $2 == "minio-secretKey")) {
      if (prev !~ "^[[:space:]]*name: " secret "$") {
        print "credential key is not bound to " secret ": " prev " / " $0 > "/dev/stderr"
        exit 1
      }
      n++
    }
    prev = $0
  }
  END {
    if (n != 9) {
      print "expected 9 credential secretKeyRefs pointing at " secret ", got " n > "/dev/stderr"
      exit 1
    }
  }
' "${existing_render}"
rm -f "${existing_render}"

ambiguous="credentials.existingSecret is set, so postgres.password, minio.accessKey, and minio.secretKey must be empty: the Secret is the only source of credentials. Unset them, or leave credentials.existingSecret empty so the chart manages foreverbull-credentials."
for setting in postgres.password=s3cret-value minio.accessKey=s3cret-value minio.secretKey=s3cret-value; do
  if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
    --set "credentials.existingSecret=${existing_name}" --set "${setting}" 2>&1)"; then
    echo "existingSecret plus ${setting%%=*} must fail" >&2
    exit 1
  fi
  if ! grep -Fq "${ambiguous}" <<< "${output}"; then
    echo "existingSecret plus ${setting%%=*} must say: ${ambiguous}" >&2
    echo "got: ${output}" >&2
    exit 1
  fi
done

if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set-string credentials.existingSecret=Bad_Name 2>&1)"; then
  echo "chart must refuse an invalid credentials.existingSecret name" >&2
  exit 1
fi
invalid_name="credentials.existingSecret must be a Kubernetes Secret name (lowercase letters, digits, '-' and '.'), got \"Bad_Name\""
if ! grep -Fq "${invalid_name}" <<< "${output}"; then
  echo "invalid credentials.existingSecret must say: ${invalid_name}" >&2
  echo "got: ${output}" >&2
  exit 1
fi

# Empty credentials with hostPort alone must generate, not fall back
# to the public defaults; only allowDefaults selects the defaults.
hostport_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set expose.hostPort=true > "${hostport_render}"
if grep -Fq 'postgres-password: "Zm9yZXZlcmJ1bGw="' "${hostport_render}" \
  || grep -Fq 'minio-secretKey: "bWluaW9hZG1pbg=="' "${hostport_render}"; then
  echo "expose.hostPort alone must not select the public default credentials" >&2
  exit 1
fi
rm -f "${hostport_render}"
defaults_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set credentials.allowDefaults=true > "${defaults_render}"
if ! grep -Fq 'postgres-password: "Zm9yZXZlcmJ1bGw="' "${defaults_render}" \
  || ! grep -Fq 'minio-secretKey: "bWluaW9hZG1pbg=="' "${defaults_render}"; then
  echo "credentials.allowDefaults=true must select the public defaults" >&2
  exit 1
fi
rm -f "${defaults_render}"

# Fail-fast migration guard. lookup is empty under helm template, so
# the shipped wiring is guarded statically below, and the factored
# condition is exercised on a copied chart whose extra template calls
# it with synthetic inputs (the copy is never installed).
helpers_for_guard="${CHART}/templates/_helpers.tpl"
for pattern in \
  'lookup "v1" "Secret" .Release.Namespace' \
  'lookup "v1" "PersistentVolumeClaim" .Release.Namespace "postgres"' \
  'lookup "apps/v1" "Deployment" .Release.Namespace "postgres"' \
  'foreverbull.requireCredentialMigration'; do
  if ! grep -Fq "${pattern}" "${helpers_for_guard}"; then
    echo "migration guard wiring is missing: ${pattern}" >&2
    exit 1
  fi
done
migration_chart="$(mktemp -d)"
trap 'rm -rf "${migration_chart}"' EXIT
cp -R "${CHART}/." "${migration_chart}/"
cat > "${migration_chart}/templates/zz-migration-check.yaml" <<'EOF'
{{- $mc := .Values.migrationCheck | default dict }}
{{- include "foreverbull.requireCredentialMigration" (list ($mc.existingPostgres | default false) ($mc.hasSecret | default false) ($mc.migrated | default false)) }}
EOF
if migration_output="$(helm template "${RELEASE}" "${migration_chart}" --namespace "${NAMESPACE}" --set migrationCheck.existingPostgres=true 2>&1)"; then
  echo "chart must fail a pre-Secret upgrade that was not migrated" >&2
  exit 1
fi
for required in 'Secret foreverbull-credentials' 'credentials.allowDefaults=true' 'postgres.password' 'minio.accessKey' 'minio.secretKey' 'rotate the password inside Postgres'; do
  if ! grep -Fq "${required}" <<< "${migration_output}"; then
    echo "migration error must mention: ${required}" >&2
    exit 1
  fi
done
helm template "${RELEASE}" "${migration_chart}" --namespace "${NAMESPACE}" --set migrationCheck.existingPostgres=true --set migrationCheck.migrated=true >/dev/null
helm template "${RELEASE}" "${migration_chart}" --namespace "${NAMESPACE}" --set migrationCheck.existingPostgres=true --set migrationCheck.hasSecret=true >/dev/null
helm template "${RELEASE}" "${migration_chart}" --namespace "${NAMESPACE}" >/dev/null
rm -rf "${migration_chart}"
trap - EXIT

# Generated credentials must stay stable across helm upgrade. The
# credential helper looks up the existing Secret in the release
# namespace and reuses its data before falling back to randAlphaNum.
# lookup only talks to a live cluster, so offline template renders
# cannot exercise it directly: guard the lookup pattern here, and
# simulate the upgrade's second pass by feeding the first render's
# generated values back as set values (what lookup returns live).
helpers="${CHART}/templates/_helpers.tpl"
if ! grep -Fq 'lookup "v1" "Secret" $root.Release.Namespace' "${helpers}" \
  || ! grep -Fq 'b64dec' "${helpers}" \
  || ! grep -Fq 'randAlphaNum 32' "${helpers}"; then
  echo "credential helper must reuse the existing Secret (lookup) before generating" >&2
  exit 1
fi
first_render="$(mktemp)"
second_render="$(mktemp)"
trap 'rm -f "${rendered}" "${broker_manifest}" "${first_render}" "${second_render}"' EXIT
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" > "${first_render}"
secret_value() {
  grep -E "^  $1: " "$2" | head -n 1 | sed -E 's/^[^:]+: "?(.*)"?$/\1/' | tr -d '"'
}
generated_pg="$(secret_value postgres-password "${first_render}")"
generated_minio="$(secret_value minio-secretKey "${first_render}")"
if [[ -z "${generated_pg}" || -z "${generated_minio}" ]]; then
  echo "first render must generate postgres and MinIO credentials" >&2
  exit 1
fi
generated_pg_clear="$(printf '%s' "${generated_pg}" | base64 -d)"
generated_minio_clear="$(printf '%s' "${generated_minio}" | base64 -d)"
if [[ ! "${generated_pg_clear}" =~ ^[-A-Za-z0-9._~]+$ || ! "${generated_minio_clear}" =~ ^[-A-Za-z0-9._~]+$ ]]; then
  echo "generated credentials must be URL-safe" >&2
  exit 1
fi
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set "postgres.password=${generated_pg_clear}" --set "minio.secretKey=${generated_minio_clear}" > "${second_render}"
if [[ "$(secret_value postgres-password "${second_render}")" != "${generated_pg}" \
  || "$(secret_value minio-secretKey "${second_render}")" != "${generated_minio}" ]]; then
  echo "credentials fed back on upgrade must render the same Secret" >&2
  exit 1
fi

if ! grep -q '^kind: NetworkPolicy$' "${first_render}"; then
  echo "chart must include a NetworkPolicy for service pods" >&2
  exit 1
fi
policy="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: NetworkPolicy(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${policy}"
if grep -E 'port: 4222|port: 9000' "${policy}"; then
  echo "service pods must not be allowed to reach NATS or MinIO" >&2
  exit 1
fi
service_policy="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: NetworkPolicy(\n|$)/ && doc ~ /(^|\n)  name: service-pod(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${service_policy}"
if ! grep -q 'app.kubernetes.io/name: foreverbull' "${service_policy}" \
  || ! grep -q 'app.kubernetes.io/component: broker' "${service_policy}" \
  || ! grep -q 'port: 53' "${service_policy}"; then
  echo "service pods must be allowed to reach the broker and DNS" >&2
  exit 1
fi
if grep -E 'port: 5432|name: postgres' "${service_policy}"; then
  echo "service pods must not reach Postgres" >&2
  exit 1
fi
if ! grep -q -- '- Ingress' "${service_policy}"; then
  echo "service pod NetworkPolicy must set policyTypes Ingress" >&2
  exit 1
fi
ingress_doc="$(awk '
  /^  ingress:$/ { grab=1 }
  /^  egress:$/ { grab=0 }
  grab { print }
' "${service_policy}")"
if [[ -z "${ingress_doc}" ]]; then
  echo "service pods must have an ingress policy" >&2
  exit 1
fi
if ! grep -q 'app.kubernetes.io/name: foreverbull' <<<"${ingress_doc}" \
  || ! grep -q 'app.kubernetes.io/component: broker' <<<"${ingress_doc}"; then
  echo "service pod ingress must allow the broker" >&2
  exit 1
fi
if ! grep -q 'protocol: TCP' <<<"${ingress_doc}" || ! grep -q 'port: 50055' <<<"${ingress_doc}"; then
  echo "service pod ingress must allow TCP 50055" >&2
  exit 1
fi
ingress_ports="$(grep -c 'port:' <<<"${ingress_doc}" || true)"
ingress_from="$(grep -c 'from:' <<<"${ingress_doc}" || true)"
if [[ "${ingress_ports}" != "1" || "${ingress_from}" != "1" ]]; then
  echo "service pod ingress must allow only TCP 50055 from the broker" >&2
  exit 1
fi
grafana_policy="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: NetworkPolicy(\n|$)/ && doc ~ /(^|\n)  name: grafana(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${grafana_policy}"
if ! grep -q 'app.kubernetes.io/name: grafana' "${grafana_policy}" \
  || ! grep -q 'app.kubernetes.io/component: broker' "${grafana_policy}" \
  || ! grep -q 'port: 50055' "${grafana_policy}"; then
  echo "grafana must be allowed to reach broker gRPC" >&2
  exit 1
fi
if grep -E 'port: 4222|port: 9000|port: 5432|name: postgres' "${grafana_policy}"; then
  echo "grafana must not reach NATS, MinIO, or Postgres" >&2
  exit 1
fi
rm -f "${policy}" "${service_policy}" "${grafana_policy}"

# The role label is on the broker pod, not the immutable Deployment
# selector. A service named foreverbull carries the name label and
# must not match. nameOverride must not move either side.
assert_broker_network_selectors() {
  local render="$1"
  local note="$2"
  python3 - "${render}" "${note}" << 'PY'
import re
import sys

path, note = sys.argv[1], sys.argv[2]
text = open(path).read()
docs = re.split(r"(?m)^---\n", text)

def fail(msg):
    print(f"{note}: {msg}", file=sys.stderr)
    sys.exit(1)

broker = None
for doc in docs:
    if re.search(r"(?m)^kind: Deployment$", doc) and re.search(r"(?m)^  name: foreverbull$", doc):
        broker = doc
        break
if broker is None:
    fail("missing broker Deployment")

sel = re.search(r"(?m)^  selector:\n    matchLabels:\n((?:      \S.*\n)+)", broker)
pod = re.search(r"(?m)^  template:\n    metadata:\n      labels:\n((?:        \S.*\n)+)", broker)
if not sel or not pod:
    fail("could not read broker selector or pod labels")

def pairs(block, indent):
    out = {}
    for line in block.splitlines():
        body = line[indent:]
        key, _, value = body.partition(":")
        out[key.strip()] = value.strip().strip('"')
    return out

selector = pairs(sel.group(1), 6)
pod_labels = pairs(pod.group(1), 8)
if "app.kubernetes.io/component" in selector:
    fail("Deployment selector must not include the broker role label")
for key in ("app.kubernetes.io/name", "app.kubernetes.io/instance"):
    if not selector.get(key) or selector.get(key) != pod_labels.get(key):
        fail(f"selector {key}={selector.get(key)!r} does not match the pod")
if pod_labels.get("app.kubernetes.io/component") != "broker":
    fail("broker pod is missing app.kubernetes.io/component=broker")
if pod_labels.get("app.kubernetes.io/name") != "foreverbull":
    fail("broker name label must stay foreverbull")

expected = {
    "app.kubernetes.io/name": pod_labels["app.kubernetes.io/name"],
    "app.kubernetes.io/instance": pod_labels["app.kubernetes.io/instance"],
    "app.kubernetes.io/component": "broker",
}
found = []
for doc in docs:
    if not re.search(r"(?m)^kind: NetworkPolicy$", doc):
        continue
    for match in re.finditer(
        r"(?m)^([ ]*)- podSelector:\n\1    matchLabels:\n((?:\1      \S.*\n)+)",
        doc,
    ):
        labels = {}
        for line in match.group(2).splitlines():
            key, _, value = line.strip().partition(":")
            labels[key.strip()] = value.strip().strip('"')
        if "app.kubernetes.io/component" in labels or labels.get("app.kubernetes.io/name") == "foreverbull":
            found.append(labels)
if len(found) != 3:
    fail(f"expected 3 broker pod selectors, found {len(found)}")
for labels in found:
    if labels != expected:
        fail(f"broker selector {labels} does not match pod labels {expected}")
if text.count("app.kubernetes.io/component: broker") != 4:
    fail("broker role label must be on the pod and the three policy selectors only")
PY
}

assert_broker_network_selectors "${first_render}" "default values"
override_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set nameOverride=custom > "${override_render}"
assert_broker_network_selectors "${override_render}" "nameOverride=custom"
rm -f "${override_render}"
if ! grep -q 'name: foreverbull-nats$' "${first_render}"; then
  echo "chart must create Secret foreverbull-nats" >&2
  exit 1
fi
if grep -Eq 'WORKER_DATABASE_URL|WORKER_DB_PASSWORD|foreverbull-worker|foreverbull_worker' "${first_render}"; then
  echo "chart must not create a worker database role or WORKER_DATABASE_URL" >&2
  exit 1
fi
if grep -A1 -E '^ +- name: NATS_PASSWORD$' "${first_render}" | grep -qE '^ +value:'; then
  echo "NATS_PASSWORD must come from a secretKeyRef, not a plain value" >&2
  exit 1
fi
nats_conf_b64="$(awk '/^  nats.conf:/{print; exit}' "${first_render}" | sed -E 's/.*"([^"]+)".*/\1/')"
nats_conf="$(printf '%s' "${nats_conf_b64}" | base64 -d)"
if ! grep -q 'user: "broker"' <<< "${nats_conf}"; then
  echo "nats config must authenticate the broker user" >&2
  exit 1
fi

if grep -A2 -E '^ +- name: AUTH_COOKIE_SECURE$' "${first_render}" | grep -q 'value: "true"'; then
  echo "default chart must leave AUTH_COOKIE_SECURE unset" >&2
  exit 1
fi
if grep -Eq 'traefik\.io|cert-manager\.io|scheme: h2c' "${first_render}"; then
  echo "default chart must not publish the Traefik gRPC route" >&2
  exit 1
fi
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set ingress.tls=true 2>&1)"; then
  echo "ingress.tls without ingress.host must fail" >&2
  exit 1
fi
if ! grep -q 'ingress.host' <<<"${output}"; then
  echo "ingress.tls failure must name ingress.host: ${output}" >&2
  exit 1
fi
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set ingress.tls=true --set ingress.host=grpc.foreverbull.test 2>&1)"; then
  echo "ingress.tls without ingress.clusterIssuer must fail" >&2
  exit 1
fi
if ! grep -q 'ingress.clusterIssuer' <<<"${output}"; then
  echo "ingress.tls failure must name ingress.clusterIssuer: ${output}" >&2
  exit 1
fi
if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" --set ingress.tls=true --set ingress.host='bad host' --set ingress.clusterIssuer=foreverbull-ca 2>&1)"; then
  echo "ingress.tls must refuse a host that is not a DNS name" >&2
  exit 1
fi
if ! grep -q 'ingress.host' <<<"${output}"; then
  echo "bad ingress.host failure must name ingress.host: ${output}" >&2
  exit 1
fi
tls_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set ingress.tls=true \
  --set ingress.host=grpc.foreverbull.test \
  --set ingress.clusterIssuer=foreverbull-ca > "${tls_render}"
if ! grep -A1 -E '^ +- name: AUTH_COOKIE_SECURE$' "${tls_render}" | grep -q 'value: "true"'; then
  echo "ingress.tls must set AUTH_COOKIE_SECURE" >&2
  exit 1
fi
for required in \
  "kind: Certificate" \
  "kind: IngressRoute" \
  "secretName: foreverbull-grpc-tls" \
  'name: "foreverbull-ca"' \
  'kind: ClusterIssuer' \
  "- \"websecure\"" \
  "Host(\`grpc.foreverbull.test\`)" \
  "port: 50055" \
  "scheme: h2c"
do
  if ! grep -Fq -- "${required}" "${tls_render}"; then
    echo "ingress.tls render missing ${required}" >&2
    exit 1
  fi
done
rm -f "${tls_render}"

# Auth stays off unless broker.auth.enabled. Public URL, Traefik trust,
# GitHub OAuth, and the Grafana read token are explicit.
auth_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set-string broker.auth.adminUsername=ada \
  --set broker.auth.trustProxy=true \
  --set-string 'broker.auth.trustedProxies=10.42.0.0/16\,10.0.0.8' \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.existingSecret=foreverbull-github-oauth \
  --set-string broker.auth.github.clientIDKey=id \
  --set-string broker.auth.github.clientSecretKey=oauth-secret \
  --set-string broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback \
  --set-string broker.auth.github.allowedOrgs=foreverbull \
  --set-string grafana.brokerToken.existingSecret=foreverbull-grafana-broker \
  --set-string grafana.brokerToken.key=broker-token \
  --set ingress.tls=true \
  --set-string ingress.host=grpc.foreverbull.test \
  --set-string ingress.clusterIssuer=foreverbull-ca > "${auth_render}"
for required in \
  'name: AUTH_ENABLED' \
  'value: "true"' \
  'name: AUTH_PUBLIC_URL' \
  'value: "https://fb.example.com"' \
  'name: AUTH_TRUST_PROXY' \
  'name: AUTH_TRUSTED_PROXIES' \
  'value: "10.42.0.0/16,10.0.0.8"' \
  'name: AUTH_GITHUB_CLIENT_ID' \
  'name: AUTH_GITHUB_CLIENT_SECRET' \
  'name: "foreverbull-github-oauth"' \
  'key: "id"' \
  'key: "oauth-secret"' \
  'name: AUTH_GITHUB_REDIRECT_URL' \
  'value: "https://fb.example.com/api/auth/github/callback"' \
  'name: AUTH_GITHUB_ALLOWED_ORGS' \
  'value: "foreverbull"' \
  'name: GRAFANA_BROKER_TOKEN' \
  'name: "foreverbull-grafana-broker"' \
  'key: "broker-token"'
do
  if ! grep -Fq -- "${required}" "${auth_render}"; then
    echo "auth render missing ${required}" >&2
    exit 1
  fi
done
for secret_env in AUTH_GITHUB_CLIENT_ID AUTH_GITHUB_CLIENT_SECRET GRAFANA_BROKER_TOKEN; do
  if grep -A1 -E "^ +- name: ${secret_env}$" "${auth_render}" | grep -qE '^ +value:'; then
    echo "${secret_env} must come from a secretKeyRef, not a plain value" >&2
    exit 1
  fi
done
if ! grep -A1 -E '^ +- name: AUTH_TRUST_PROXY$' "${auth_render}" | grep -q 'value: "true"'; then
  echo "broker.auth.trustProxy must render AUTH_TRUST_PROXY=true" >&2
  exit 1
fi
rm -f "${auth_render}"

derived="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set ingress.tls=true \
  --set-string ingress.host=grpc.foreverbull.test \
  --set-string ingress.clusterIssuer=foreverbull-ca > "${derived}"
if ! grep -A1 -E '^ +- name: AUTH_PUBLIC_URL$' "${derived}" | grep -q 'value: "https://grpc.foreverbull.test"'; then
  echo "auth must derive AUTH_PUBLIC_URL from ingress.host when ingress.tls is true" >&2
  exit 1
fi
rm -f "${derived}"

http_derived="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set-string ingress.host=fb.example.com > "${http_derived}"
if ! grep -A1 -E '^ +- name: AUTH_PUBLIC_URL$' "${http_derived}" | grep -q 'value: "http://fb.example.com"'; then
  echo "auth must derive http://ingress.host when ingress.tls is false" >&2
  exit 1
fi
rm -f "${http_derived}"

explicit="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set ingress.tls=true \
  --set-string ingress.host=grpc.foreverbull.test \
  --set-string ingress.clusterIssuer=foreverbull-ca > "${explicit}"
if ! grep -A1 -E '^ +- name: AUTH_PUBLIC_URL$' "${explicit}" | grep -q 'value: "https://fb.example.com"'; then
  echo "broker.auth.publicURL must win over the derived ingress host" >&2
  exit 1
fi
if grep -q 'name: AUTH_TRUST_PROXY' "${explicit}"; then
  echo "trust stays unset unless broker.auth.trustProxy is true" >&2
  exit 1
fi
if grep -q 'name: GRAFANA_BROKER_TOKEN' "${explicit}"; then
  echo "grafana token stays unset unless grafana.brokerToken.existingSecret is set" >&2
  exit 1
fi
rm -f "${explicit}"

ipv6="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.trustProxy=true \
  --set-string 'broker.auth.trustedProxies=2001:db8::/32' > "${ipv6}"
if ! grep -A1 -E '^ +- name: AUTH_TRUSTED_PROXIES$' "${ipv6}" | grep -q 'value: "2001:db8::/32"'; then
  echo "trustedProxies must accept an IPv6 CIDR" >&2
  exit 1
fi
rm -f "${ipv6}"

# A release upgraded with --reuse-values may omit the new nested keys.
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.github=null \
  --set grafana.brokerToken=null \
  --set broker.auth.trustProxy=null \
  --set broker.auth.publicURL=null \
  --set broker.auth.trustedProxies=null >/dev/null

# trustProxy false keeps the proxy env unset even when a CIDR list is present.
# GitHub and the Grafana token stay unset until their own switches are set.
off_values="$(mktemp)"
cat > "${off_values}" << 'EOF'
broker:
  auth:
    enabled: true
    publicURL: https://fb.example.com
    trustProxy: false
    trustedProxies: "10.42.0.0/16,10.0.0.8"
EOF
off_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" -f "${off_values}" > "${off_render}"
if ! grep -A1 -E '^ +- name: AUTH_PUBLIC_URL$' "${off_render}" | grep -q 'value: "https://fb.example.com"'; then
  echo "auth with a public URL must set AUTH_PUBLIC_URL" >&2
  exit 1
fi
for absent in AUTH_TRUST_PROXY AUTH_TRUSTED_PROXIES AUTH_GITHUB_CLIENT_ID AUTH_GITHUB_CLIENT_SECRET AUTH_GITHUB_REDIRECT_URL AUTH_GITHUB_ALLOWED_ORGS GRAFANA_BROKER_TOKEN; do
  if grep -q "name: ${absent}" "${off_render}"; then
    echo "auth without ${absent#AUTH_} must not set ${absent}" >&2
    exit 1
  fi
done
rm -f "${off_values}" "${off_render}"

slash1="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.trustProxy=true \
  --set-string 'broker.auth.trustedProxies=0.0.0.0/1' > "${slash1}"
if ! grep -A1 -E '^ +- name: AUTH_TRUSTED_PROXIES$' "${slash1}" | grep -q 'value: "0.0.0.0/1"'; then
  echo "a /1 prefix must be kept; only /0 is refused" >&2
  exit 1
fi
rm -f "${slash1}"

clean_values="$(mktemp)"
cat > "${clean_values}" << 'EOF'
broker:
  auth:
    enabled: true
    publicURL: https://fb.example.com
    trustProxy: true
    trustedProxies: " 10.42.0.0/16 , 10.0.0.5 ,2001:db8::/32 "
EOF
clean_render="$(mktemp)"
helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" -f "${clean_values}" > "${clean_render}"
if ! grep -A1 -E '^ +- name: AUTH_TRUSTED_PROXIES$' "${clean_render}" | grep -q 'value: "10.42.0.0/16,10.0.0.5,2001:db8::/32"'; then
  echo "trustedProxies must emit the trimmed entries joined by commas" >&2
  exit 1
fi
rm -f "${clean_values}" "${clean_render}"

extract_fail() {
  awk '
    /^Error: execution error at \(/ {
      sub(/^Error: execution error at \([^)]*\): /, "")
      print
      cap=1
      next
    }
    cap && (/^Use --debug/ || /^$/) { exit }
    cap { print }
  '
}

# The full failure text must match, line for line.
refuse_exact() {
  local message="$1"
  shift
  local output got line
  if output="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" "$@" 2>&1)"; then
    echo "chart must refuse: $*" >&2
    exit 1
  fi
  got="$(printf '%s\n' "${output}" | extract_fail)"
  if [[ "${got}" != "${message}" ]]; then
    echo "refusal mismatch for: $*" >&2
    echo "WANT <<EOF" >&2
    printf '%s\n' "${message}" >&2
    echo "EOF" >&2
    echo "GOT <<EOF" >&2
    printf '%s\n' "${got}" >&2
    echo "EOF" >&2
    exit 1
  fi
  while IFS= read -r line || [[ -n "${line}" ]]; do
    if ! printf '%s\n' "${got}" | grep -Fxq -- "${line}"; then
      echo "failure line is not exact: ${line}" >&2
      exit 1
    fi
  done <<< "${message}"
}

refuse_values() {
  local message="$1"
  local file
  file="$(mktemp)"
  cat > "${file}"
  refuse_exact "${message}" -f "${file}"
  rm -f "${file}"
}

missing_public="broker.auth.enabled is true, but the chart has no browser address for the broker. Set broker.auth.publicURL, for example https://fb.example.com, or set ingress.host to a DNS name."
empty_proxies="broker.auth.trustProxy is true, but broker.auth.trustedProxies is empty, so X-Forwarded-For would be taken from any client. Set broker.auth.trustedProxies to Traefik's in-cluster CIDR, for example 10.42.0.0/16."
github_needs_auth="broker.auth.github.enabled is true, but broker.auth.enabled is false. GitHub login needs authentication, so set broker.auth.enabled=true too."
empty_secret="broker.auth.github.enabled requires broker.auth.github.existingSecret, the Secret that holds the GitHub client id and secret. Create it as shown under Authentication in deploy/README.md, then set broker.auth.github.existingSecret to its name."
empty_redirect="broker.auth.github.enabled requires broker.auth.github.redirectURL, the GitHub callback URL, for example https://fb.example.com/api/auth/github/callback."

world_message() {
  printf 'broker.auth.trustedProxies can'\''t include "%s", because it matches every address. Set it to Traefik'\''s in-cluster CIDR, for example 10.42.0.0/16.' "$1"
}
bad_message() {
  printf 'broker.auth.trustedProxies must be a comma-separated list of IP addresses or CIDRs, but "%s" isn'\''t one.' "$1"
}

refuse_exact "${missing_public}" --set broker.auth.enabled=true
refuse_exact "broker.auth.publicURL must be an http or https origin, got \"ftp://fb.example.com\"" \
  --set broker.auth.enabled=true --set-string broker.auth.publicURL=ftp://fb.example.com
refuse_exact "broker.auth.publicURL must be an http or https origin, got \"https://fb.example.com:abc\"" \
  --set broker.auth.enabled=true --set-string broker.auth.publicURL=https://fb.example.com:abc
refuse_exact "${missing_public}" \
  --set broker.auth.enabled=true --set-string ingress.host=localhost
refuse_exact "${empty_proxies}" --set broker.auth.trustProxy=true
refuse_values "${empty_proxies}" << 'EOF'
broker:
  auth:
    trustProxy: true
    trustedProxies: ",,,"
EOF
refuse_values "${empty_proxies}" << 'EOF'
broker:
  auth:
    trustProxy: true
    trustedProxies: " , "
EOF
for cidr in '0.0.0.0/0' '::/0' '0::0/0' '::0/0' '0:0:0:0:0:0:0:0/0' '1.2.3.4/0' '10.0.0.1/0'; do
  refuse_exact "$(world_message "${cidr}")" \
    --set broker.auth.trustProxy=true --set-string "broker.auth.trustedProxies=${cidr}"
done
for bad in '999.1.1.1' '010.1.1.1/8' 'abc:' '::::'; do
  refuse_exact "$(bad_message "${bad}")" --set-string "broker.auth.trustedProxies=${bad}"
done
refuse_exact 'broker.auth.trustProxy must be true or false, got "yes"' --set-string broker.auth.trustProxy=yes
refuse_exact "${github_needs_auth}" \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.existingSecret=foreverbull-github-oauth \
  --set-string broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback
refuse_exact "${empty_secret}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback
refuse_exact "${empty_redirect}" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.existingSecret=foreverbull-github-oauth
refuse_exact "broker.auth.github.redirectURL must be an http or https URL, got \"https://fb.example.com:abc\"" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.existingSecret=foreverbull-github-oauth \
  --set-string broker.auth.github.redirectURL=https://fb.example.com:abc
refuse_exact "grafana.brokerToken.existingSecret must be a Kubernetes Secret name (lowercase letters, digits, '-' and '.'), got \"Bad_Name\"" \
  --set-string grafana.brokerToken.existingSecret=Bad_Name
refuse_exact "broker.auth.github.existingSecret must be a Kubernetes Secret name (lowercase letters, digits, '-' and '.'), got \"Bad_Name\"" \
  --set broker.auth.enabled=true \
  --set-string broker.auth.publicURL=https://fb.example.com \
  --set broker.auth.github.enabled=true \
  --set-string broker.auth.github.existingSecret=Bad_Name \
  --set-string broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback
refuse_exact "grafana.brokerToken.key must be a Secret key (letters, digits, '-', '_' and '.'), got \"bad key\"" \
  --set-string grafana.brokerToken.existingSecret=foreverbull-grafana-broker \
  --set-string grafana.brokerToken.key='bad key'
refuse_values "$(printf '%s\n  %s\n  %s' "broker.auth settings can't be used:" "${empty_proxies}" "${missing_public}")" << 'EOF'
broker:
  auth:
    enabled: true
    trustProxy: true
EOF
refuse_values "$(printf '%s\n  %s\n  %s' "broker.auth settings can't be used:" "$(bad_message '999.1.1.1')" "$(world_message '0.0.0.0/0')")" << 'EOF'
broker:
  auth:
    trustedProxies: "999.1.1.1,0.0.0.0/0"
EOF
refuse_values "$(printf '%s\n  %s\n  %s' "broker.auth settings can't be used:" "${empty_secret}" "${empty_redirect}")" << 'EOF'
broker:
  auth:
    enabled: true
    publicURL: https://fb.example.com
    github:
      enabled: true
EOF

# Non-root policy for app and infra Deployments. ${rendered} includes the
# default template and the Kind hostPort template, so each Deployment is
# checked more than once.
# Documents are split to files: mawk does not pass a NUL record to read -d ''.
deploy_docs="$(mktemp -d)"
awk -v dir="${deploy_docs}" '
  function flush() {
    if (doc ~ /(^|\n)kind: Deployment(\n|$)/) {
      n++
      path = dir "/" n
      printf "%s", doc > path
      close(path)
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${rendered}"
app_seen_foreverbull=0
app_seen_zipline=0
app_seen_grafana=0
infra_seen_postgres=0
infra_seen_nats=0
infra_seen_minio=0
for doc_path in "${deploy_docs}"/*; do
  [[ -f "${doc_path}" ]] || continue
  name="$(awk '/^  name: /{print $2; exit}' "${doc_path}")"
  case "${name}" in
    foreverbull|zipline|grafana)
      uid=10001
      if [[ "${name}" == "grafana" ]]; then
        uid=472
      fi
      for required in \
        "runAsNonRoot: true" \
        "runAsUser: ${uid}" \
        "allowPrivilegeEscalation: false" \
        "type: RuntimeDefault"
      do
        if ! grep -Fq "${required}" "${doc_path}"; then
          echo "${name} deployment must set ${required}" >&2
          exit 1
        fi
      done
      if ! grep -Eq '^[[:space:]]+- ALL$' "${doc_path}"; then
        echo "${name} deployment must drop capability ALL" >&2
        exit 1
      fi
      if grep -Eq 'privileged:[[:space:]]*true' "${doc_path}"; then
        echo "${name} deployment must not be privileged" >&2
        exit 1
      fi
      if [[ "${name}" == "grafana" ]] && ! grep -Fq 'fsGroup: 472' "${doc_path}"; then
        echo "grafana must keep fsGroup 472" >&2
        exit 1
      fi
      if [[ "${name}" == "foreverbull" ]] && ! grep -Fq 'type: Recreate' "${doc_path}"; then
        echo "broker deployment must use Recreate" >&2
        exit 1
      fi
      case "${name}" in
        foreverbull) app_seen_foreverbull=$((app_seen_foreverbull + 1)) ;;
        zipline) app_seen_zipline=$((app_seen_zipline + 1)) ;;
        grafana) app_seen_grafana=$((app_seen_grafana + 1)) ;;
      esac
      ;;
    postgres|nats|minio)
      uid=1000
      fs_group=1000
      if [[ "${name}" == "postgres" ]]; then
        uid=70
        fs_group=70
      fi
      for required in \
        "runAsNonRoot: true" \
        "runAsUser: ${uid}" \
        "fsGroup: ${fs_group}" \
        "allowPrivilegeEscalation: false" \
        "type: RuntimeDefault"
      do
        if ! grep -Fq "${required}" "${doc_path}"; then
          echo "${name} deployment must set ${required}" >&2
          exit 1
        fi
      done
      if [[ "${name}" == "postgres" ]] && ! grep -Fq 'runAsGroup: 70' "${doc_path}"; then
        echo "postgres deployment must set runAsGroup: 70" >&2
        exit 1
      fi
      if ! grep -Eq '^[[:space:]]+- ALL$' "${doc_path}"; then
        echo "${name} deployment must drop capability ALL" >&2
        exit 1
      fi
      if grep -Eq 'privileged:[[:space:]]*true' "${doc_path}"; then
        echo "${name} deployment must not be privileged" >&2
        exit 1
      fi
      case "${name}" in
        postgres) infra_seen_postgres=$((infra_seen_postgres + 1)) ;;
        nats) infra_seen_nats=$((infra_seen_nats + 1)) ;;
        minio) infra_seen_minio=$((infra_seen_minio + 1)) ;;
      esac
      ;;
  esac
done
rm -rf "${deploy_docs}"

# Zipline's Python storage client has no default endpoint or keys, so the
# chart sets every one; the keys come from the credentials Secret.
zipline_manifest="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: Deployment(\n|$)/ && doc ~ /(^|\n)  name: zipline(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${rendered}" > "${zipline_manifest}"
for env_name in STORAGE_ENDPOINT STORAGE_ACCESS_KEY STORAGE_SECRET_KEY STORAGE_SECURE; do
  if ! grep -qE "^ +- name: ${env_name}$" "${zipline_manifest}"; then
    echo "zipline must set ${env_name}" >&2
    exit 1
  fi
done
for env_name in STORAGE_ACCESS_KEY STORAGE_SECRET_KEY; do
  if grep -A1 -E "^ +- name: ${env_name}$" "${zipline_manifest}" | grep -qE '^ +value:'; then
    echo "${env_name} must come from a secretKeyRef, not a plain value" >&2
    exit 1
  fi
done
if ! grep -A1 -E '^ +- name: STORAGE_SECURE$' "${zipline_manifest}" | grep -qE '^ +value: "(true|false)"$'; then
  echo "STORAGE_SECURE must render as \"true\" or \"false\"" >&2
  exit 1
fi
rm -f "${zipline_manifest}"

for pair in \
  "foreverbull:${app_seen_foreverbull}" \
  "zipline:${app_seen_zipline}" \
  "grafana:${app_seen_grafana}" \
  "postgres:${infra_seen_postgres}" \
  "nats:${infra_seen_nats}" \
  "minio:${infra_seen_minio}"
do
  workload="${pair%%:*}"
  count="${pair##*:}"
  if [[ "${count}" -lt 1 ]]; then
    echo "rendered chart is missing Deployment ${workload}" >&2
    exit 1
  fi
done

# Service-pod hardening: the broker Role, the dedicated ServiceAccount,
# DNS selectors, and the resource env the broker reads.
role_doc="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: Role(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${role_doc}"
if ! grep -q 'resources: \["pods"\]' "${role_doc}"; then
  echo "broker Role must allow only pods" >&2
  exit 1
fi
if grep -Eq 'pods/log|pods/status|services|watch' "${role_doc}"; then
  echo "broker Role must not include pods/log, pods/status, services, or watch" >&2
  exit 1
fi
for verb in get list create delete; do
  if ! grep -q "\"${verb}\"" "${role_doc}"; then
    echo "broker Role is missing verb ${verb}" >&2
    exit 1
  fi
done
rm -f "${role_doc}"

service_sa="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: ServiceAccount(\n|$)/ && doc ~ /(^|\n)  name: foreverbull-service(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${service_sa}"
if [[ ! -s "${service_sa}" ]]; then
  echo "chart must create ServiceAccount foreverbull-service" >&2
  exit 1
fi
if ! grep -q 'automountServiceAccountToken: false' "${service_sa}"; then
  echo "foreverbull-service must set automountServiceAccountToken false" >&2
  exit 1
fi
rm -f "${service_sa}"
bindings="$(mktemp)"
awk '
  function flush() {
    if (doc ~ /(^|\n)kind: RoleBinding(\n|$)/) {
      printf "%s", doc
    }
  }
  $0 == "---" { flush(); doc = ""; next }
  { doc = doc $0 "\n" }
  END { flush() }
' "${first_render}" > "${bindings}"
if grep -q 'foreverbull-service' "${bindings}"; then
  echo "foreverbull-service must not have a RoleBinding" >&2
  exit 1
fi
rm -f "${bindings}"

for env_name in POD_NAME POD_UID SERVICE_POD_SERVICE_ACCOUNT \
  SERVICE_POD_CPU_REQUEST SERVICE_POD_MEMORY_REQUEST SERVICE_POD_CPU_LIMIT \
  SERVICE_POD_MEMORY_LIMIT SERVICE_POD_EPHEMERAL_STORAGE_LIMIT; do
  if ! grep -q "name: ${env_name}" "${first_render}"; then
    echo "broker must set ${env_name}" >&2
    exit 1
  fi
done
if ! grep -A1 'name: SERVICE_POD_CPU_REQUEST' "${first_render}" | grep -q 'value: "100m"'; then
  echo "SERVICE_POD_CPU_REQUEST must default to 100m" >&2
  exit 1
fi
if ! grep -A1 'name: SERVICE_POD_MEMORY_REQUEST' "${first_render}" | grep -q 'value: "256Mi"'; then
  echo "SERVICE_POD_MEMORY_REQUEST must default to 256Mi" >&2
  exit 1
fi
if ! grep -A1 'name: SERVICE_POD_CPU_LIMIT' "${first_render}" | grep -q 'value: "1"'; then
  echo "SERVICE_POD_CPU_LIMIT must default to 1" >&2
  exit 1
fi
if ! grep -A1 'name: SERVICE_POD_MEMORY_LIMIT' "${first_render}" | grep -q 'value: "1Gi"'; then
  echo "SERVICE_POD_MEMORY_LIMIT must default to 1Gi" >&2
  exit 1
fi
if ! grep -A1 'name: SERVICE_POD_EPHEMERAL_STORAGE_LIMIT' "${first_render}" | grep -q 'value: "1Gi"'; then
  echo "SERVICE_POD_EPHEMERAL_STORAGE_LIMIT must default to 1Gi" >&2
  exit 1
fi
if ! grep -A1 'name: SERVICE_POD_SERVICE_ACCOUNT' "${first_render}" | grep -q 'value: "foreverbull-service"'; then
  echo "SERVICE_POD_SERVICE_ACCOUNT must default to foreverbull-service" >&2
  exit 1
fi

for policy_name in service-pod grafana; do
  policy_doc="$(mktemp)"
  awk -v name="${policy_name}" '
    function flush() {
      if (doc ~ /(^|\n)kind: NetworkPolicy(\n|$)/ && doc ~ "(^|\n)  name: " name "(\n|$)") {
        printf "%s", doc
      }
    }
    $0 == "---" { flush(); doc = ""; next }
    { doc = doc $0 "\n" }
    END { flush() }
  ' "${first_render}" > "${policy_doc}"
  if ! grep -q 'kubernetes.io/metadata.name: "kube-system"' "${policy_doc}" \
    || ! grep -q 'k8s-app: kube-dns' "${policy_doc}"; then
    echo "${policy_name} NetworkPolicy must select kube-dns in kube-system" >&2
    rm -f "${policy_doc}"
    exit 1
  fi
  rm -f "${policy_doc}"
done

if bad_qty="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.services.resources.requests.cpu=nope 2>&1)"; then
  echo "broker.services.resources.requests.cpu=nope must fail helm template" >&2
  exit 1
fi
if ! grep -q 'broker.services.resources.requests.cpu' <<<"${bad_qty}" \
  || ! grep -q 'nope' <<<"${bad_qty}"; then
  echo "bad quantity failure must name the value: ${bad_qty}" >&2
  exit 1
fi
for zero in 0 0Mi; do
  if zero_qty="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
    --set "broker.services.resources.requests.memory=${zero}" 2>&1)"; then
    echo "broker.services.resources.requests.memory=${zero} must fail helm template" >&2
    exit 1
  fi
  if ! grep -q 'broker.services.resources.requests.memory' <<<"${zero_qty}" \
    || ! grep -q "got \"${zero}\"" <<<"${zero_qty}"; then
    echo "zero quantity failure must name the value: ${zero_qty}" >&2
    exit 1
  fi
done
if low_limit="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set broker.services.resources.limits.memory=128Mi 2>&1)"; then
  echo "a memory limit below its request must fail helm template" >&2
  exit 1
fi
if ! grep -q '128Mi' <<<"${low_limit}" || ! grep -q '256Mi' <<<"${low_limit}"; then
  echo "limit-below-request failure must name both values: ${low_limit}" >&2
  exit 1
fi

absent="$(helm template "${RELEASE}" "${CHART}" --namespace "${NAMESPACE}" \
  --set serviceAccount.servicePods=null \
  --set networkPolicy.dns=null \
  --set broker.services.resources=null)"
if ! grep -q 'name: foreverbull-service' <<<"${absent}" \
  || ! grep -q 'k8s-app: kube-dns' <<<"${absent}" \
  || ! grep -q 'value: "100m"' <<<"${absent}"; then
  echo "absent servicePods, dns, and resources keys must still render the defaults" >&2
  exit 1
fi

echo "helm chart checks passed"
