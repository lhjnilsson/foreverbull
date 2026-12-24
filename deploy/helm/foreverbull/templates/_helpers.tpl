{{- define "foreverbull.validate" -}}
{{- if and .Values.expose.hostPort (gt (int .Values.replicaCount) 1) }}
{{- fail "replicaCount must be 1 when expose.hostPort is true" }}
{{- end }}
{{- /* Startup marks CREATED and INTERVIEW services ERROR. Two brokers would both do it. */}}
{{- if gt (int .Values.replicaCount) 1 }}
{{- fail "replicaCount must be 0 or 1: the service check sweep assumes a single broker" }}
{{- end }}
{{- /* The broker refuses a TRADING_ENABLED or LOG_LEVEL it cannot read, so
the chart refuses it first with the value name. */}}
{{- if not (kindIs "bool" .Values.broker.trading.enabled) }}
{{- fail (printf "broker.trading.enabled must be true or false, got %q" (toString .Values.broker.trading.enabled)) }}
{{- end }}
{{- if not (kindIs "bool" .Values.broker.services.start.enabled) }}
{{- fail (printf "broker.services.start.enabled must be true or false, got %q" (toString .Values.broker.services.start.enabled)) }}
{{- end }}
{{- /* Captured so a bad maxRunning fails here and the number is not written into the manifest. */ -}}
{{- $_ := include "foreverbull.servicePodMaxRunning" . -}}
{{- $_ := include "foreverbull.servicePodPullPolicy" . -}}
{{- if not (has (toString .Values.broker.logLevel) (list "debug" "info" "warning" "error")) }}
{{- fail (printf "broker.logLevel must be debug, info, warning, or error, got %q" (toString .Values.broker.logLevel)) }}
{{- end }}
{{- $exchange := .Values.broker.stooqExchange | default "" | toString }}
{{- if and $exchange (ne ($exchange | upper) "US") }}
{{- fail (printf "broker.stooqExchange must be US, got %q" $exchange) }}
{{- end }}
{{- /* The password is expanded raw into POSTGRES_URL/DATABASE_URL
($(POSTGRES_PASSWORD) in foreverbull.postgresURL); Kubernetes does not
URL-encode it, so a set value with reserved characters breaks the DSN.
Generated (randAlphaNum) and local default values are already safe.
The MinIO secret key gets the same rule, so both set credentials obey
one URL-safe contract. */}}
{{- /* credentials.existingSecret is an operator Secret. The chart does
not generate values and does not look the Secret up: helm template
and dry-run return an empty lookup, and a missing Secret should
surface as CreateContainerConfigError. The operator owns matching
the password Postgres was initialised with, so the pre-Secret
migration check below must not run. Chart values set at the same
time would be a second source. */}}
{{- $existingCredentials := include "foreverbull.existingCredentialsSecret" . }}
{{- if $existingCredentials }}
{{- $nameErr := include "foreverbull.secretNameError" (list "credentials.existingSecret" $existingCredentials) }}
{{- if $nameErr }}
{{- fail $nameErr }}
{{- end }}
{{- if or .Values.postgres.password .Values.minio.accessKey .Values.minio.secretKey }}
{{- fail "credentials.existingSecret is set, so postgres.password, minio.accessKey, and minio.secretKey must be empty: the Secret is the only source of credentials. Unset them, or leave credentials.existingSecret empty so the chart manages foreverbull-credentials." }}
{{- end }}
{{- end }}
{{- if and .Values.postgres.password (not (regexMatch "^[-A-Za-z0-9._~]+$" (.Values.postgres.password | toString))) }}
{{- fail "postgres.password must be URL-safe (letters, digits and -._~ are safe)" }}
{{- end }}
{{- if and .Values.minio.secretKey (not (regexMatch "^[-A-Za-z0-9._~]+$" (.Values.minio.secretKey | toString))) }}
{{- fail "minio.secretKey must be URL-safe (letters, digits and -._~ are safe)" }}
{{- end }}
{{- /* Fail fast on a pre-Secret install: an existing Postgres (PVC or
Deployment postgres in the release namespace) with no Secret
foreverbull-credentials yet would otherwise get a fresh generated
password, which Postgres ignores after first init, locking every
client out. lookup is live-cluster only; under helm template all
lookups are empty, so this stays a fresh-install render offline.
Explicit migration is setting all three old values, or opting into
the public defaults with credentials.allowDefaults=true.
Skipped when credentials.existingSecret is set: the chart is not
generating a password, and the operator owns the match. */}}
{{- if not $existingCredentials }}
{{- $credentialsSecret := lookup "v1" "Secret" .Release.Namespace (include "foreverbull.credentialsSecretName" .) }}
{{- $postgresPVC := lookup "v1" "PersistentVolumeClaim" .Release.Namespace "postgres" }}
{{- $postgresWorkload := lookup "apps/v1" "Deployment" .Release.Namespace "postgres" }}
{{- $existingPostgres := or $postgresPVC $postgresWorkload }}
{{- $allowDefaults := and .Values.credentials .Values.credentials.allowDefaults }}
{{- $allMigrated := and .Values.postgres.password .Values.minio.accessKey .Values.minio.secretKey }}
{{- $migrated := or $allMigrated $allowDefaults }}
{{- include "foreverbull.requireCredentialMigration" (list (not (empty $existingPostgres)) (not (empty $credentialsSecret)) (not (empty $migrated))) }}
{{- end }}
{{- /* Remote gRPC TLS reuses the cluster's cert-manager issuer. A missing
host or issuer would render a route that cannot get a certificate. */}}
{{- if .Values.ingress.tls }}
{{- $host := .Values.ingress.host | default "" | toString }}
{{- if not (eq (include "foreverbull.isDNSName" $host) "true") }}
{{- fail (printf "ingress.host must be a DNS name when ingress.tls is true, got %q" $host) }}
{{- end }}
{{- $issuer := .Values.ingress.clusterIssuer | default "" | toString }}
{{- if or (gt (len $issuer) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$" $issuer)) }}
{{- fail (printf "ingress.clusterIssuer must name a cert-manager ClusterIssuer when ingress.tls is true, got %q" $issuer) }}
{{- end }}
{{- $entry := .Values.ingress.entryPoint | default "websecure" | toString }}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $entry) }}
{{- fail (printf "ingress.entryPoint must be a Traefik entrypoint name when ingress.tls is true, got %q" $entry) }}
{{- end }}
{{- end }}
{{- include "foreverbull.validateAuth" . }}
{{- $_ := include "foreverbull.requireServicePodResources" . }}
{{- end }}

{{- /* A DNS name with at least two labels, not a numeric address. The same
rule ingress.tls uses for ingress.host. */ -}}
{{- define "foreverbull.isDNSName" -}}
{{- $host := . | toString -}}
{{- if and (le (len $host) 253) (regexMatch "^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$" $host) (not (regexMatch "^[0-9.]+$" $host)) }}true{{- end -}}
{{- end }}

{{- /* http(s) origin. The host stops at ":" so a non-numeric port is refused. */ -}}
{{- define "foreverbull.isHTTPOrigin" -}}
{{- $raw := . | toString | trim -}}
{{- if regexMatch "^https?://[^[:space:]/@:]+(:[0-9]{1,5})?(/[^[:space:]?#]*)?$" $raw }}true{{- end -}}
{{- end }}

{{- /* Arguments: label, raw URL. Prints the trimmed origin or fails. */ -}}
{{- define "foreverbull.requireHTTPOrigin" -}}
{{- $label := index . 0 -}}
{{- $raw := index . 1 | toString | trim -}}
{{- if ne (include "foreverbull.isHTTPOrigin" $raw) "true" -}}
{{- fail (printf "%s must be an http or https origin, got %q" $label $raw) -}}
{{- end -}}
{{- $raw -}}
{{- end }}

{{- /* AUTH_PUBLIC_URL. An explicit broker.auth.publicURL wins. Otherwise a
clean ingress.host becomes https:// when ingress.tls is true and http://
otherwise. Empty means the caller must require an explicit value. */ -}}
{{- define "foreverbull.authPublicURL" -}}
{{- $explicit := "" -}}
{{- if .Values.broker.auth -}}
{{- $explicit = .Values.broker.auth.publicURL | default "" | toString | trim -}}
{{- end -}}
{{- if $explicit -}}
{{- include "foreverbull.requireHTTPOrigin" (list "broker.auth.publicURL" $explicit) -}}
{{- else -}}
{{- $host := .Values.ingress.host | default "" | toString | trim -}}
{{- if eq (include "foreverbull.isDNSName" $host) "true" -}}
{{- if .Values.ingress.tls }}https{{- else }}http{{- end }}://{{ $host }}
{{- end -}}
{{- end -}}
{{- end }}

{{- define "foreverbull.secretNameError" -}}
{{- $label := index . 0 -}}
{{- $name := index . 1 | toString | trim -}}
{{- if or (eq $name "") (gt (len $name) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$" $name)) -}}
{{- printf "%s must be a Kubernetes Secret name (lowercase letters, digits, '-' and '.'), got %q" $label $name -}}
{{- end -}}
{{- end }}

{{- define "foreverbull.secretName" -}}
{{- $label := index . 0 -}}
{{- $name := index . 1 | toString | trim -}}
{{- $err := include "foreverbull.secretNameError" (list $label $name) -}}
{{- if $err -}}
{{- fail $err -}}
{{- end -}}
{{- $name -}}
{{- end }}

{{- define "foreverbull.secretKeyError" -}}
{{- $label := index . 0 -}}
{{- $key := index . 1 | toString | trim -}}
{{- if or (eq $key "") (gt (len $key) 253) (not (regexMatch "^[-._a-zA-Z0-9]+$" $key)) -}}
{{- printf "%s must be a Secret key (letters, digits, '-', '_' and '.'), got %q" $label $key -}}
{{- end -}}
{{- end }}

{{- define "foreverbull.secretKey" -}}
{{- $label := index . 0 -}}
{{- $key := index . 1 | toString | trim -}}
{{- $err := include "foreverbull.secretKeyError" (list $label $key) -}}
{{- if $err -}}
{{- fail $err -}}
{{- end -}}
{{- $key -}}
{{- end }}

{{- /* Four decimal octets, 0-255, no leading zero. Same rule as netip.parseIPv4. */ -}}
{{- define "foreverbull.isIPv4" -}}
{{- $parts := splitList "." (. | toString) -}}
{{- if eq (len $parts) 4 -}}
{{- $ok := true -}}
{{- range $parts -}}
{{- if not (regexMatch "^(0|[1-9][0-9]{0,2})$" .) -}}
{{- $ok = false -}}
{{- else if gt (atoi .) 255 -}}
{{- $ok = false -}}
{{- end -}}
{{- end -}}
{{- if $ok }}true{{- end -}}
{{- end -}}
{{- end }}

{{- define "foreverbull.isHexGroup" -}}
{{- if regexMatch "^[0-9a-fA-F]{1,4}$" (. | toString) }}true{{- end -}}
{{- end }}

{{- /* One side of an IPv6 address, with "::" already removed. Prints the
number of 16-bit groups, or bad. An embedded IPv4 is the last field and
counts as two groups. */ -}}
{{- define "foreverbull.ipv6SideCount" -}}
{{- $s := . | toString -}}
{{- if eq $s "" -}}
0
{{- else -}}
{{- $parts := splitList ":" $s -}}
{{- $n := len $parts -}}
{{- $bad := false -}}
{{- $count := 0 -}}
{{- range $i, $p := $parts -}}
{{- if or $bad (eq $p "") -}}
{{- $bad = true -}}
{{- else if contains "." $p -}}
{{- if or (ne (add $i 1) $n) (ne (include "foreverbull.isIPv4" $p) "true") -}}
{{- $bad = true -}}
{{- else -}}
{{- $count = add $count 2 -}}
{{- end -}}
{{- else if ne (include "foreverbull.isHexGroup" $p) "true" -}}
{{- $bad = true -}}
{{- else -}}
{{- $count = add $count 1 -}}
{{- end -}}
{{- end -}}
{{- if $bad -}}bad{{- else -}}{{ $count }}{{- end -}}
{{- end -}}
{{- end }}

{{- /* netip.parseIPv6, plus the ParseCIDR rejection of a zone. */ -}}
{{- define "foreverbull.isIPv6" -}}
{{- $s := . | toString -}}
{{- if and (contains ":" $s) (not (contains "%" $s)) -}}
{{- $ells := div (sub (len $s) (len (replace "::" "" $s))) 2 -}}
{{- if eq $ells 0 -}}
{{- if eq (trim (include "foreverbull.ipv6SideCount" $s)) "8" }}true{{- end -}}
{{- else if eq $ells 1 -}}
{{- $sp := splitn "::" 2 $s -}}
{{- $left := trim (include "foreverbull.ipv6SideCount" $sp._0) -}}
{{- $right := trim (include "foreverbull.ipv6SideCount" $sp._1) -}}
{{- if and (ne $left "bad") (ne $right "bad") (lt (add (int $left) (int $right)) 8) }}true{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{- /* ok, world (prefix length 0), or bad. A bare address is /32 or /128,
matching ParseTrustedProxies before net.ParseCIDR. The mask is dtoi: digits
only, value within the address size. */ -}}
{{- define "foreverbull.proxyEntryClass" -}}
{{- $entry := . | toString -}}
{{- $addr := $entry -}}
{{- $mask := "" -}}
{{- $hasMask := contains "/" $entry -}}
{{- if $hasMask -}}
{{- $sp := splitn "/" 2 $entry -}}
{{- $addr = $sp._0 -}}
{{- $mask = $sp._1 -}}
{{- end -}}
{{- $v6 := false -}}
{{- $okAddr := false -}}
{{- if regexMatch "^[^.]*:" $addr -}}
{{- $v6 = true -}}
{{- if eq (include "foreverbull.isIPv6" $addr) "true" -}}
{{- $okAddr = true -}}
{{- end -}}
{{- else if regexMatch "^[^:]*\\." $addr -}}
{{- if eq (include "foreverbull.isIPv4" $addr) "true" -}}
{{- $okAddr = true -}}
{{- end -}}
{{- end -}}
{{- if not $okAddr -}}
bad
{{- else -}}
{{- $bits := 32 -}}
{{- if $v6 -}}
{{- $bits = 128 -}}
{{- end -}}
{{- $prefix := $bits -}}
{{- $maskOK := true -}}
{{- if $hasMask -}}
{{- if or (eq $mask "") (not (regexMatch "^[0-9]+$" $mask)) (gt (len $mask) 4) -}}
{{- $maskOK = false -}}
{{- else -}}
{{- $prefix = atoi $mask -}}
{{- if gt $prefix $bits -}}
{{- $maskOK = false -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if not $maskOK -}}
bad
{{- else if eq (int $prefix) 0 -}}
world
{{- else -}}
ok
{{- end -}}
{{- end -}}
{{- end }}

{{- /* Non-empty trimmed entries, joined without spaces. */ -}}
{{- define "foreverbull.cleanTrustedProxies" -}}
{{- $out := "" -}}
{{- $n := 0 -}}
{{- range splitList "," (. | toString) -}}
{{- $entry := trim . -}}
{{- if $entry -}}
{{- if gt $n 0 -}}
{{- $out = printf "%s,%s" $out $entry -}}
{{- else -}}
{{- $out = $entry -}}
{{- end -}}
{{- $n = add $n 1 -}}
{{- end -}}
{{- end -}}
{{- $out -}}
{{- end }}

{{- /* One sentence when a single setting is wrong. Two or more are listed
under one heading, in this order: trustProxy type, trusted-proxy entries,
github.enabled type, GitHub without auth, GitHub Secret and redirect,
public URL, Grafana token. */ -}}
{{- define "foreverbull.validateAuth" -}}
{{- $auth := .Values.broker.auth -}}
{{- if not $auth -}}
{{- fail "broker.auth is required" -}}
{{- end -}}
{{- $errs := list -}}
{{- $trust := false -}}
{{- if kindIs "bool" $auth.trustProxy -}}
{{- $trust = $auth.trustProxy -}}
{{- else if $auth.trustProxy -}}
{{- $errs = append $errs (printf "broker.auth.trustProxy must be true or false, got %q" (toString $auth.trustProxy)) -}}
{{- end -}}
{{- $clean := include "foreverbull.cleanTrustedProxies" ($auth.trustedProxies | default "" | toString) -}}
{{- if and $trust (eq $clean "") -}}
{{- $errs = append $errs "broker.auth.trustProxy is true, but broker.auth.trustedProxies is empty, so X-Forwarded-For would be taken from any client. Set broker.auth.trustedProxies to Traefik's in-cluster CIDR, for example 10.42.0.0/16." -}}
{{- else if $clean -}}
{{- range splitList "," $clean -}}
{{- $class := trim (include "foreverbull.proxyEntryClass" .) -}}
{{- if eq $class "world" -}}
{{- $errs = append $errs (printf "broker.auth.trustedProxies can't include %q, because it matches every address. Set it to Traefik's in-cluster CIDR, for example 10.42.0.0/16." .) -}}
{{- else if ne $class "ok" -}}
{{- $errs = append $errs (printf "broker.auth.trustedProxies must be a comma-separated list of IP addresses or CIDRs, but %q isn't one." .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $githubOn := false -}}
{{- if $auth.github -}}
{{- if kindIs "bool" $auth.github.enabled -}}
{{- $githubOn = $auth.github.enabled -}}
{{- else if $auth.github.enabled -}}
{{- $errs = append $errs (printf "broker.auth.github.enabled must be true or false, got %q" (toString $auth.github.enabled)) -}}
{{- end -}}
{{- end -}}
{{- if and $githubOn (not $auth.enabled) -}}
{{- $errs = append $errs "broker.auth.github.enabled is true, but broker.auth.enabled is false. GitHub login needs authentication, so set broker.auth.enabled=true too." -}}
{{- end -}}
{{- if $githubOn -}}
{{- $githubSecret := $auth.github.existingSecret | default "" | toString | trim -}}
{{- if eq $githubSecret "" -}}
{{- $errs = append $errs "broker.auth.github.enabled requires broker.auth.github.existingSecret, the Secret that holds the GitHub client id and secret. Create it as shown under Authentication in deploy/README.md, then set broker.auth.github.existingSecret to its name." -}}
{{- else -}}
{{- $nameErr := include "foreverbull.secretNameError" (list "broker.auth.github.existingSecret" $githubSecret) -}}
{{- if $nameErr -}}
{{- $errs = append $errs $nameErr -}}
{{- end -}}
{{- end -}}
{{- $idKey := $auth.github.clientIDKey | default "client-id" | toString | trim -}}
{{- if eq $idKey "" -}}
{{- $idKey = "client-id" -}}
{{- end -}}
{{- $idErr := include "foreverbull.secretKeyError" (list "broker.auth.github.clientIDKey" $idKey) -}}
{{- if $idErr -}}
{{- $errs = append $errs $idErr -}}
{{- end -}}
{{- $secKey := $auth.github.clientSecretKey | default "client-secret" | toString | trim -}}
{{- if eq $secKey "" -}}
{{- $secKey = "client-secret" -}}
{{- end -}}
{{- $secErr := include "foreverbull.secretKeyError" (list "broker.auth.github.clientSecretKey" $secKey) -}}
{{- if $secErr -}}
{{- $errs = append $errs $secErr -}}
{{- end -}}
{{- $redirect := $auth.github.redirectURL | default "" | toString | trim -}}
{{- if eq $redirect "" -}}
{{- $errs = append $errs "broker.auth.github.enabled requires broker.auth.github.redirectURL, the GitHub callback URL, for example https://fb.example.com/api/auth/github/callback." -}}
{{- else if ne (include "foreverbull.isHTTPOrigin" $redirect) "true" -}}
{{- $errs = append $errs (printf "broker.auth.github.redirectURL must be an http or https URL, got %q" $redirect) -}}
{{- end -}}
{{- end -}}
{{- $explicit := $auth.publicURL | default "" | toString | trim -}}
{{- if and $explicit (ne (include "foreverbull.isHTTPOrigin" $explicit) "true") -}}
{{- $errs = append $errs (printf "broker.auth.publicURL must be an http or https origin, got %q" $explicit) -}}
{{- else if and $auth.enabled (eq $explicit "") -}}
{{- $host := $.Values.ingress.host | default "" | toString | trim -}}
{{- if ne (include "foreverbull.isDNSName" $host) "true" -}}
{{- $errs = append $errs "broker.auth.enabled is true, but the chart has no browser address for the broker. Set broker.auth.publicURL, for example https://fb.example.com, or set ingress.host to a DNS name." -}}
{{- end -}}
{{- end -}}
{{- if and $.Values.grafana $.Values.grafana.brokerToken -}}
{{- $tokenSecret := $.Values.grafana.brokerToken.existingSecret | default "" | toString | trim -}}
{{- if $tokenSecret -}}
{{- $tokenNameErr := include "foreverbull.secretNameError" (list "grafana.brokerToken.existingSecret" $tokenSecret) -}}
{{- if $tokenNameErr -}}
{{- $errs = append $errs $tokenNameErr -}}
{{- end -}}
{{- $tokenKey := $.Values.grafana.brokerToken.key | default "token" | toString | trim -}}
{{- if eq $tokenKey "" -}}
{{- $tokenKey = "token" -}}
{{- end -}}
{{- $tokenKeyErr := include "foreverbull.secretKeyError" (list "grafana.brokerToken.key" $tokenKey) -}}
{{- if $tokenKeyErr -}}
{{- $errs = append $errs $tokenKeyErr -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if eq (len $errs) 1 -}}
{{- fail (index $errs 0) -}}
{{- else if gt (len $errs) 1 -}}
{{- $lines := list "broker.auth settings can't be used:" -}}
{{- range $errs -}}
{{- $lines = append $lines (printf "  %s" .) -}}
{{- end -}}
{{- fail (join "\n" $lines) -}}
{{- end -}}
{{- end }}

{{- /* Arguments: existingPostgres hasSecret migrated. Split out so
check-chart can call it with synthetic inputs on a copied chart. */}}
{{- define "foreverbull.requireCredentialMigration" -}}
{{- $existingPostgres := index . 0 }}
{{- $hasSecret := index . 1 }}
{{- $migrated := index . 2 }}
{{- if and $existingPostgres (not $hasSecret) (not $migrated) }}
{{- fail "existing Postgres found but Secret foreverbull-credentials does not exist yet, and the old credentials were not migrated: a generated password would not match the password Postgres was initialised with. Migration: (1) on the first upgrade, set postgres.password, minio.accessKey and minio.secretKey to the values the existing install uses, together with credentials.allowDefaults=true if those are the public defaults (foreverbull / minioadmin), and upgrade with Helm (never helm template output); (2) after that upgrade, rotate the password inside Postgres (ALTER USER) and set postgres.password to the new URL-safe value; (3) then remove credentials.allowDefaults=true. Fresh installs need none of this." }}
{{- end }}
{{- end }}

{{- define "foreverbull.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "foreverbull.labels" -}}
helm.sh/chart: {{ include "foreverbull.chart" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: foreverbull
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
platform: foreverbull
{{- end }}

{{- define "foreverbull.selectorLabels" -}}
app.kubernetes.io/name: {{ .name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
{{- end }}

{{- /* Role label for broker pods. It stays off Deployment
spec.selector.matchLabels, because that selector is immutable. */ -}}
{{- define "foreverbull.brokerComponentLabel" -}}
app.kubernetes.io/component: broker
{{- end }}

{{- /* NetworkPolicy identity for broker pods. The name label is not
enough: a service pod sets app.kubernetes.io/name to the service
name, and that name can be foreverbull. nameOverride is not read. */ -}}
{{- define "foreverbull.brokerPodSelector" -}}
{{- include "foreverbull.selectorLabels" (dict "name" "foreverbull" "root" .) }}
{{ include "foreverbull.brokerComponentLabel" . }}
{{- end }}

{{- define "foreverbull.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default "foreverbull" .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "foreverbull.image" -}}
{{- $repo := index . 0 }}
{{- $tag := index . 1 }}
{{- $defaultTag := index . 2 }}
{{- printf "%s:%s" $repo ($tag | default $defaultTag) }}
{{- end }}

{{- /* $(POSTGRES_PASSWORD) is expanded by Kubernetes from the env var above it. */ -}}
{{- define "foreverbull.postgresURL" -}}
postgres://{{ .Values.postgres.user }}:$(POSTGRES_PASSWORD)@postgres:{{ .Values.postgres.port }}/{{ .Values.postgres.database }}
{{- end }}

{{- /* Trimmed credentials.existingSecret, or empty when the chart
should create Secret foreverbull-credentials. */ -}}
{{- define "foreverbull.existingCredentialsSecret" -}}
{{- if .Values.credentials -}}
{{- .Values.credentials.existingSecret | default "" | toString | trim -}}
{{- end -}}
{{- end }}

{{- /* Secret the workloads read. An operator name is checked with
secretNameError; empty keeps the chart-managed Secret. */ -}}
{{- define "foreverbull.credentialsSecretName" -}}
{{- $existing := include "foreverbull.existingCredentialsSecret" . -}}
{{- if $existing -}}
{{- $err := include "foreverbull.secretNameError" (list "credentials.existingSecret" $existing) -}}
{{- if $err -}}
{{- fail $err -}}
{{- end -}}
{{- $existing -}}
{{- else -}}
foreverbull-credentials
{{- end -}}
{{- end }}

{{- /*
A password kept in its own Secret. lookup reuses the live value so an
upgrade does not rotate it. helm template has no live Secret, so it
renders a fresh alphanumeric value.
*/ -}}
{{- define "foreverbull.generatedSecret" -}}
{{- $root := index . 0 }}
{{- $name := index . 1 }}
{{- $key := index . 2 }}
{{- $existing := lookup "v1" "Secret" $root.Release.Namespace $name }}
{{- if and $existing $existing.data (hasKey $existing.data $key) }}
{{- index $existing.data $key | b64dec }}
{{- else }}
{{- randAlphaNum 32 }}
{{- end }}
{{- end }}

{{- /*
One credential for Secret foreverbull-credentials. Arguments: list root key
value localDefault generatedDefault secret. generatedDefault "" means random.
expose.hostPort is networking only and never authorises a default:
a set public default, and an empty value resolving to the public
default, both require credentials.allowDefaults=true explicitly
(fbenv passes it for local Kind). Otherwise an empty value is the
value already in the Secret, else generated.
credentials.existingSecret must not reach this helper: the chart
does not generate those values.
*/ -}}
{{- define "foreverbull.credential" -}}
{{- $root := index . 0 }}
{{- if include "foreverbull.existingCredentialsSecret" $root }}
{{- fail "credentials.existingSecret is set, so the chart must not generate Postgres or MinIO credentials. This is a bug in the foreverbull chart. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message." }}
{{- end }}
{{- $key := index . 1 }}
{{- $value := index . 2 | default "" | toString }}
{{- $localDefault := index . 3 }}
{{- $generated := index . 4 }}
{{- $secret := index . 5 }}
{{- $allowDefaults := and $root.Values.credentials $root.Values.credentials.allowDefaults }}
{{- if $value }}
{{- if and $secret (eq $value $localDefault) (not $allowDefaults) }}
{{- fail (printf "%s is the public default %q, so anyone who knows the chart could log in. Fix: remove %s from your values (or set it to \"\") to generate one, set your own URL-safe value, or set credentials.allowDefaults=true only for a local or throwaway cluster." $key $value $key) }}
{{- end }}
{{- $value }}
{{- else if $allowDefaults }}
{{- $localDefault }}
{{- else }}
{{- $secretKey := $key | replace "." "-" }}
{{- $existing := lookup "v1" "Secret" $root.Release.Namespace (include "foreverbull.credentialsSecretName" $root) }}
{{- if and $existing $existing.data (hasKey $existing.data $secretKey) }}
{{- index $existing.data $secretKey | b64dec }}
{{- else if $generated }}
{{- $generated }}
{{- else }}
{{- randAlphaNum 32 }}
{{- end }}
{{- end }}
{{- end }}

{{- /*
A tag that starts with sha256: is a digest pin (repository@sha256:…). Any other
tag stays repository:tag, including the immutable sha-<shortsha> registry tag.
*/ -}}
{{- define "foreverbull.appImage" -}}
{{- $repo := index . 0 }}
{{- $tag := index . 1 }}
{{- $defaultTag := index . 2 }}
{{- $prefix := index . 3 }}
{{- $resolved := $tag | default $defaultTag }}
{{- if and $prefix (not (contains "/" $repo)) }}
{{- if hasPrefix "sha256:" $resolved }}
{{- printf "%s/%s@%s" (trimSuffix "/" $prefix) $repo $resolved }}
{{- else }}
{{- printf "%s/%s:%s" (trimSuffix "/" $prefix) $repo $resolved }}
{{- end }}
{{- else }}
{{- if hasPrefix "sha256:" $resolved }}
{{- printf "%s@%s" $repo $resolved }}
{{- else }}
{{- printf "%s:%s" $repo $resolved }}
{{- end }}
{{- end }}
{{- end }}

{{/*
App containers (broker, zipline, grafana). Pass runAsUser.
Kind hostPort publishes only ports above 1024, so local fbenv installs
use this same policy.
*/}}
{{- define "foreverbull.appPodSecurityContext" -}}
runAsNonRoot: true
runAsUser: {{ .runAsUser }}
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "foreverbull.appContainerSecurityContext" -}}
runAsNonRoot: true
runAsUser: {{ .runAsUser }}
allowPrivilegeEscalation: false
capabilities:
  drop:
    - ALL
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{/*
Infra containers (postgres, nats, minio). Pass runAsUser.
Pass runAsGroup when the image account has a matching primary group.
The pod keeps fsGroup so the data volume is writable by that group.
Kind hostPort publishes Postgres 5432, NATS 4222, and MinIO 9000, all
above 1024, so local fbenv installs use this same policy.
*/}}
{{- define "foreverbull.infraPodSecurityContext" -}}
runAsNonRoot: true
runAsUser: {{ .runAsUser }}
{{- if hasKey . "runAsGroup" }}
runAsGroup: {{ .runAsGroup }}
{{- end }}
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "foreverbull.infraContainerSecurityContext" -}}
runAsNonRoot: true
runAsUser: {{ .runAsUser }}
{{- if hasKey . "runAsGroup" }}
runAsGroup: {{ .runAsGroup }}
{{- end }}
allowPrivilegeEscalation: false
capabilities:
  drop:
    - ALL
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- /* Service-pod quantity. Arguments: root, requests|limits, key, fallback, error label. */ -}}
{{- define "foreverbull.servicePodQuantity" -}}
{{- $raw := include "foreverbull.servicePodResource" (list (index . 0) (index . 1) (index . 2) (index . 3)) -}}
{{- include "foreverbull.mustQuantity" (list (index . 4) $raw) -}}
{{- end }}

{{- /* Absent keys (helm upgrade --reuse-values) fall back to the chart default. */ -}}
{{- define "foreverbull.servicePodResource" -}}
{{- $root := index . 0 -}}
{{- $side := index . 1 -}}
{{- $key := index . 2 -}}
{{- $fallback := index . 3 -}}
{{- $services := dict -}}
{{- if and $root.Values.broker $root.Values.broker.services -}}
{{- $services = $root.Values.broker.services -}}
{{- end -}}
{{- $resources := $services.resources | default dict -}}
{{- $group := index $resources $side | default dict -}}
{{- if hasKey $group $key -}}
{{- index $group $key | toString | trim -}}
{{- else -}}
{{- $fallback -}}
{{- end -}}
{{- end }}

{{- define "foreverbull.mustQuantity" -}}
{{- $label := index . 0 -}}
{{- $raw := index . 1 | toString | trim -}}
{{- if not (regexMatch "^([0-9]+(\\.[0-9]*)?|\\.[0-9]+)([eE][-+]?[0-9]+)?(Ki|Mi|Gi|Ti|Pi|Ei|m|k|M|G|T|P|E)?$" $raw) -}}
{{- fail (printf "%s must be a Kubernetes quantity, got %q" $label $raw) -}}
{{- end -}}
{{- if le (float64 (include "foreverbull.quantityNumber" $raw)) 0.0 -}}
{{- fail (printf "%s must be a Kubernetes quantity, got %q" $label $raw) -}}
{{- end -}}
{{- $raw -}}
{{- end }}

{{- define "foreverbull.quantityNumber" -}}
{{- $raw := . | toString | trim -}}
{{- $suffix := "" -}}
{{- range $candidate := list "Ki" "Mi" "Gi" "Ti" "Pi" "Ei" "k" "M" "G" "T" "P" "E" "m" -}}
{{- if and (eq $suffix "") (hasSuffix $candidate $raw) -}}
{{- $suffix = $candidate -}}
{{- end -}}
{{- end -}}
{{- $number := trimSuffix $suffix $raw -}}
{{- $scale := 1.0 -}}
{{- if eq $suffix "m" -}}{{- $scale = 0.001 -}}
{{- else if eq $suffix "k" -}}{{- $scale = 1000.0 -}}
{{- else if eq $suffix "M" -}}{{- $scale = 1000000.0 -}}
{{- else if eq $suffix "G" -}}{{- $scale = 1000000000.0 -}}
{{- else if eq $suffix "T" -}}{{- $scale = 1000000000000.0 -}}
{{- else if eq $suffix "P" -}}{{- $scale = 1000000000000000.0 -}}
{{- else if eq $suffix "E" -}}{{- $scale = 1000000000000000000.0 -}}
{{- else if eq $suffix "Ki" -}}{{- $scale = 1024.0 -}}
{{- else if eq $suffix "Mi" -}}{{- $scale = 1048576.0 -}}
{{- else if eq $suffix "Gi" -}}{{- $scale = 1073741824.0 -}}
{{- else if eq $suffix "Ti" -}}{{- $scale = 1099511627776.0 -}}
{{- else if eq $suffix "Pi" -}}{{- $scale = 1125899906842624.0 -}}
{{- else if eq $suffix "Ei" -}}{{- $scale = 1152921504606846976.0 -}}
{{- end -}}
{{- mulf (float64 $number) $scale -}}
{{- end }}

{{- define "foreverbull.requireQuantityOrder" -}}
{{- $limitLabel := index . 0 -}}
{{- $limit := index . 1 -}}
{{- $requestLabel := index . 2 -}}
{{- $request := index . 3 -}}
{{- if lt (float64 (include "foreverbull.quantityNumber" $limit)) (float64 (include "foreverbull.quantityNumber" $request)) -}}
{{- fail (printf "%s %q is below %s %q" $limitLabel $limit $requestLabel $request) -}}
{{- end -}}
{{- end }}

{{- /* SERVICE_POD_MAX_RUNNING. Missing is 8. The ceiling matches environment.ServicePodMaxRunningMax. */ -}}
{{- define "foreverbull.servicePodMaxRunning" -}}
{{- $raw := .Values.broker.services.maxRunning -}}
{{- if kindIs "invalid" $raw -}}
{{- $raw = 8 -}}
{{- end -}}
{{- $kind := kindOf $raw -}}
{{- if and (ne $kind "float64") (ne $kind "int") (ne $kind "int64") -}}
{{- fail (printf "broker.services.maxRunning must be a whole number from 1 to 64, got %q" (toString $raw)) -}}
{{- end -}}
{{- $n := int $raw -}}
{{- if or (lt $n 1) (gt $n 64) -}}
{{- fail (printf "broker.services.maxRunning must be a whole number from 1 to 64, got %v" $raw) -}}
{{- end -}}
{{- $shown := regexReplaceAll "\\.0+$" (toString $raw) "" -}}
{{- if ne (toString $n) $shown -}}
{{- fail (printf "broker.services.maxRunning must be a whole number from 1 to 64, got %v" $raw) -}}
{{- end -}}
{{- $n -}}
{{- end -}}

{{- /* SERVICE_POD_PULL_POLICY. Empty keeps the broker default. */ -}}
{{- define "foreverbull.servicePodPullPolicy" -}}
{{- $raw := .Values.broker.services.pullPolicy | default "" | toString | trim -}}
{{- if and $raw (ne $raw "Always") (ne $raw "IfNotPresent") (ne $raw "Never") -}}
{{- fail (printf "broker.services.pullPolicy must be Always, IfNotPresent, or Never, got %q" $raw) -}}
{{- end -}}
{{- $raw -}}
{{- end -}}

{{- define "foreverbull.servicePodCPURequest" -}}
{{- include "foreverbull.servicePodQuantity" (list . "requests" "cpu" "100m" "broker.services.resources.requests.cpu") -}}
{{- end }}

{{- define "foreverbull.servicePodMemoryRequest" -}}
{{- include "foreverbull.servicePodQuantity" (list . "requests" "memory" "256Mi" "broker.services.resources.requests.memory") -}}
{{- end }}

{{- define "foreverbull.servicePodCPULimit" -}}
{{- include "foreverbull.servicePodQuantity" (list . "limits" "cpu" "1" "broker.services.resources.limits.cpu") -}}
{{- end }}

{{- define "foreverbull.servicePodMemoryLimit" -}}
{{- include "foreverbull.servicePodQuantity" (list . "limits" "memory" "1Gi" "broker.services.resources.limits.memory") -}}
{{- end }}

{{- define "foreverbull.servicePodEphemeralStorageLimit" -}}
{{- include "foreverbull.servicePodQuantity" (list . "limits" "ephemeralStorage" "1Gi" "broker.services.resources.limits.ephemeralStorage") -}}
{{- end }}

{{- define "foreverbull.requireServicePodResources" -}}
{{- $cpuRequest := include "foreverbull.servicePodCPURequest" . -}}
{{- $cpuLimit := include "foreverbull.servicePodCPULimit" . -}}
{{- $memoryRequest := include "foreverbull.servicePodMemoryRequest" . -}}
{{- $memoryLimit := include "foreverbull.servicePodMemoryLimit" . -}}
{{- $ephemeral := include "foreverbull.servicePodEphemeralStorageLimit" . -}}
{{- $_ := $ephemeral -}}
{{- include "foreverbull.requireQuantityOrder" (list "broker.services.resources.limits.cpu" $cpuLimit "broker.services.resources.requests.cpu" $cpuRequest) -}}
{{- include "foreverbull.requireQuantityOrder" (list "broker.services.resources.limits.memory" $memoryLimit "broker.services.resources.requests.memory" $memoryRequest) -}}
{{- end }}

{{- /* Empty when serviceAccount.servicePods.create is false. A missing key is the default account. */ -}}
{{- define "foreverbull.servicePodServiceAccountName" -}}
{{- $sa := .Values.serviceAccount | default dict -}}
{{- $pods := index $sa "servicePods" | default dict -}}
{{- $create := true -}}
{{- if hasKey $pods "create" -}}
{{- $create = $pods.create -}}
{{- end -}}
{{- if $create -}}
{{- $pods.name | default "foreverbull-service" -}}
{{- end -}}
{{- end }}

{{- /* DNS egress shared by the service-pod and grafana NetworkPolicies. */ -}}
{{- define "foreverbull.dnsEgress" -}}
{{- $dns := dict -}}
{{- if .Values.networkPolicy -}}
{{- $dns = .Values.networkPolicy.dns | default dict -}}
{{- end -}}
{{- $namespace := $dns.namespace | default "kube-system" -}}
{{- $labels := $dns.podLabels | default (dict "k8s-app" "kube-dns") -}}
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ $namespace | quote }}
      podSelector:
        matchLabels:
          {{- toYaml $labels | nindent 10 }}
  ports:
    - protocol: UDP
      port: 53
    - protocol: TCP
      port: 53
{{- end }}
