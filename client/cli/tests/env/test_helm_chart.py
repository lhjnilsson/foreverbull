import shutil
import subprocess

from pathlib import Path

import pytest
import yaml


CHART_RELATIVE = Path("deploy") / "helm" / "foreverbull"
WORKLOADS = ("postgres", "nats", "minio", "zipline", "foreverbull", "grafana")


def _chart_path() -> Path:
    start = Path(__file__).resolve()
    for path in [start, *start.parents]:
        chart = path / CHART_RELATIVE
        if (chart / "Chart.yaml").is_file():
            return chart
    raise FileNotFoundError("Helm chart not found: deploy/helm/foreverbull")


helm = shutil.which("helm")
pytestmark = pytest.mark.skipif(helm is None, reason="helm is not installed")


def _run_helm(*args: str) -> subprocess.CompletedProcess[str]:
    assert helm is not None
    return subprocess.run([helm, *args], check=False, capture_output=True, text=True)


def _load_docs(rendered: str) -> list[dict]:
    docs = []
    for doc in yaml.safe_load_all(rendered):
        if isinstance(doc, dict) and doc.get("kind"):
            docs.append(doc)
    return docs


def _docs_of_kind(docs: list[dict], kind: str) -> list[dict]:
    return [doc for doc in docs if doc.get("kind") == kind]


def _broker_mounts() -> list[dict]:
    return [
        {"name": "trading-profiles", "mountPath": "/etc/foreverbull", "readOnly": True},
        {"name": "admin-password", "mountPath": "/etc/foreverbull-admin", "readOnly": True},
    ]


def _broker_volumes() -> list[dict]:
    return [
        {
            "name": "trading-profiles",
            "secret": {
                "secretName": "foreverbull-trading",
                "optional": True,
                "items": [{"key": "profiles.yaml", "path": "profiles.yaml"}],
            },
        },
        {
            "name": "admin-password",
            "secret": {
                "secretName": "foreverbull-admin",
                "optional": True,
                "items": [{"key": "password", "path": "password"}],
            },
        },
    ]


@pytest.fixture(scope="module")
def chart() -> Path:
    return _chart_path()


APP_RUN_AS_USER = {
    "foreverbull": 10001,
    "zipline": 10001,
    "grafana": 472,
}
INFRA_RUNTIME = {
    "postgres": {"runAsUser": 70, "runAsGroup": 70, "fsGroup": 70},
    "nats": {"runAsUser": 1000, "fsGroup": 1000},
    "minio": {"runAsUser": 1000, "fsGroup": 1000},
}


def _assert_nonroot_context(spec: dict, uid: int, gid: int | None = None) -> None:
    pod_context = spec["securityContext"]
    assert pod_context["runAsNonRoot"] is True
    assert pod_context["runAsUser"] == uid
    assert pod_context["seccompProfile"] == {"type": "RuntimeDefault"}
    container = spec["containers"][0]["securityContext"]
    assert container["runAsNonRoot"] is True
    assert container["runAsUser"] == uid
    assert container["allowPrivilegeEscalation"] is False
    assert container["capabilities"] == {"drop": ["ALL"]}
    assert container["seccompProfile"] == {"type": "RuntimeDefault"}
    assert container.get("privileged") is not True
    assert "hostPID" not in spec
    assert "hostNetwork" not in spec
    if gid is None:
        assert "runAsGroup" not in pod_context
        assert "runAsGroup" not in container
        return
    assert pod_context["runAsGroup"] == gid
    assert container["runAsGroup"] == gid


def _assert_runtime_hardening(docs: list[dict]) -> None:
    deployments = {doc["metadata"]["name"]: doc for doc in _docs_of_kind(docs, "Deployment")}
    for name, uid in APP_RUN_AS_USER.items():
        spec = deployments[name]["spec"]["template"]["spec"]
        _assert_nonroot_context(spec, uid)
    assert deployments["foreverbull"]["spec"]["template"]["spec"]["automountServiceAccountToken"] is True
    assert deployments["grafana"]["spec"]["template"]["spec"]["securityContext"]["fsGroup"] == 472
    for name, expected in INFRA_RUNTIME.items():
        spec = deployments[name]["spec"]["template"]["spec"]
        _assert_nonroot_context(spec, expected["runAsUser"], expected.get("runAsGroup"))
        assert spec["securityContext"]["fsGroup"] == expected["fsGroup"]


def test_helm_lint(chart: Path):
    result = _run_helm("lint", str(chart))
    assert result.returncode == 0, result.stdout + result.stderr
    assert "0 chart(s) failed" in result.stdout or "1 chart(s) linted" in result.stdout


def test_helm_template_has_rbac_and_no_docker_sock(chart: Path):
    result = _run_helm("template", "foreverbull", str(chart), "--namespace", "foreverbull")
    assert result.returncode == 0, result.stdout + result.stderr
    rendered = result.stdout
    assert "/var/run/docker.sock" not in rendered
    assert "docker.sock" not in rendered

    docs = _load_docs(rendered)
    kinds = {doc["kind"] for doc in docs}
    assert "ServiceAccount" in kinds
    assert "Role" in kinds
    assert "RoleBinding" in kinds

    roles = _docs_of_kind(docs, "Role")
    assert roles
    verbs: set[str] = set()
    resources: set[str] = set()
    for rule in roles[0].get("rules") or []:
        verbs.update(rule.get("verbs") or [])
        resources.update(rule.get("resources") or [])
    assert verbs == {"get", "list", "create", "delete"}
    assert resources == {"pods"}

    bindings = _docs_of_kind(docs, "RoleBinding")
    assert bindings
    subjects = bindings[0].get("subjects") or []
    assert any(s.get("kind") == "ServiceAccount" and s.get("name") == "foreverbull" for s in subjects)

    deployments = {doc["metadata"]["name"]: doc for doc in _docs_of_kind(docs, "Deployment")}
    assert set(WORKLOADS) <= set(deployments)
    broker = deployments["foreverbull"]
    spec = broker["spec"]["template"]["spec"]
    assert spec.get("serviceAccountName") == "foreverbull"
    container = spec["containers"][0]
    env = {item["name"]: item.get("value") for item in container.get("env") or []}
    assert env.get("TRADING_ENABLED") == "false"
    assert env.get("TRADING_PROFILES_FILE") == "/etc/foreverbull/profiles.yaml"
    assert env.get("AUTH_ADMIN_PASSWORD_FILE") == "/etc/foreverbull-admin/password"
    assert "AUTH_ENABLED" not in env
    for forbidden in (
        "ALPACA_MARKETS_API_KEY",
        "ALPACA_MARKETS_API_SECRET",
        "SAXO_ACCESS_TOKEN",
        "IG_PASSWORD",
        "IBKR_ACCESS_TOKEN",
        "TRADING_PROVIDER",
        "TRADING_ALLOW_LIVE_URL",
        "api.alpaca.markets",
    ):
        assert forbidden not in env
        assert forbidden not in rendered
    mounts = container.get("volumeMounts") or []
    assert mounts == _broker_mounts()
    volumes = spec.get("volumes") or []
    assert volumes == _broker_volumes()

    grafana_env = {
        item["name"]: item.get("value")
        for item in deployments["grafana"]["spec"]["template"]["spec"]["containers"][0].get("env") or []
    }
    assert grafana_env.get("BROKER_URL") == "foreverbull:50055"
    assert grafana_env.get("FOREVERBULL_WEB_URL") == ""
    _assert_runtime_hardening(docs)


def test_helm_web_url_empty_or_subpath(chart: Path):
    empty = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set-string",
        "grafana.webUrl=",
    )
    assert empty.returncode == 0, empty.stdout + empty.stderr
    assert _grafana_env(empty.stdout).get("FOREVERBULL_WEB_URL") == ""

    subpath = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set-string",
        "grafana.webUrl=https://example.com/fb/",
    )
    assert subpath.returncode == 0, subpath.stdout + subpath.stderr
    assert _grafana_env(subpath.stdout).get("FOREVERBULL_WEB_URL") == "https://example.com/fb/"


def _grafana_env(rendered: str) -> dict[str, str]:
    docs = _load_docs(rendered)
    deployments = {doc["metadata"]["name"]: doc for doc in _docs_of_kind(docs, "Deployment")}
    env = deployments["grafana"]["spec"]["template"]["spec"]["containers"][0].get("env") or []
    return {item["name"]: item.get("value") for item in env}


def test_helm_template_hostport_still_has_no_docker_sock(chart: Path):
    result = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set",
        "expose.hostPort=true",
        "--set",
        "global.imageTag=local",
    )
    assert result.returncode == 0, result.stdout + result.stderr
    assert "/var/run/docker.sock" not in result.stdout
    docs = _load_docs(result.stdout)
    broker = next(doc for doc in _docs_of_kind(docs, "Deployment") if doc["metadata"]["name"] == "foreverbull")
    ports = broker["spec"]["template"]["spec"]["containers"][0]["ports"]
    grpc = next(port for port in ports if port.get("name") == "grpc")
    assert grpc.get("hostPort") == 50055
    spec = broker["spec"]["template"]["spec"]
    volumes = spec.get("volumes") or []
    mounts = spec["containers"][0].get("volumeMounts") or []
    assert volumes == _broker_volumes()
    assert mounts == _broker_mounts()
    assert "/var/run/docker.sock" not in result.stdout
    _assert_runtime_hardening(docs)


def _env_items(rendered: str, deployment: str) -> list[dict]:
    docs = _load_docs(rendered)
    deployments = {doc["metadata"]["name"]: doc for doc in _docs_of_kind(docs, "Deployment")}
    return deployments[deployment]["spec"]["template"]["spec"]["containers"][0].get("env") or []


def test_helm_remote_auth_is_opt_in(chart: Path):
    default = _run_helm("template", "foreverbull", str(chart), "--namespace", "foreverbull")
    assert default.returncode == 0, default.stdout + default.stderr
    for name in (
        "AUTH_PUBLIC_URL",
        "AUTH_TRUST_PROXY",
        "AUTH_TRUSTED_PROXIES",
        "AUTH_GITHUB_CLIENT_ID",
        "AUTH_GITHUB_CLIENT_SECRET",
        "GRAFANA_BROKER_TOKEN",
    ):
        assert name not in default.stdout

    enabled = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set",
        "broker.auth.enabled=true",
        "--set-string",
        "broker.auth.publicURL=https://fb.example.com",
        "--set",
        "broker.auth.trustProxy=true",
        "--set-string",
        "broker.auth.trustedProxies=10.42.0.0/16",
        "--set",
        "broker.auth.github.enabled=true",
        "--set-string",
        "broker.auth.github.existingSecret=foreverbull-github-oauth",
        "--set-string",
        "broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback",
        "--set-string",
        "broker.auth.github.allowedOrgs=foreverbull",
        "--set-string",
        "grafana.brokerToken.existingSecret=foreverbull-grafana-broker",
    )
    assert enabled.returncode == 0, enabled.stdout + enabled.stderr
    broker = {item["name"]: item for item in _env_items(enabled.stdout, "foreverbull")}
    assert broker["AUTH_PUBLIC_URL"]["value"] == "https://fb.example.com"
    assert broker["AUTH_TRUST_PROXY"]["value"] == "true"
    assert broker["AUTH_TRUSTED_PROXIES"]["value"] == "10.42.0.0/16"
    github = broker["AUTH_GITHUB_CLIENT_SECRET"]["valueFrom"]["secretKeyRef"]
    assert github == {"name": "foreverbull-github-oauth", "key": "client-secret"}
    assert "value" not in broker["AUTH_GITHUB_CLIENT_ID"]
    assert broker["AUTH_GITHUB_REDIRECT_URL"]["value"] == "https://fb.example.com/api/auth/github/callback"
    assert broker["AUTH_GITHUB_ALLOWED_ORGS"]["value"] == "foreverbull"
    grafana = {item["name"]: item for item in _env_items(enabled.stdout, "grafana")}
    token = grafana["GRAFANA_BROKER_TOKEN"]["valueFrom"]["secretKeyRef"]
    assert token == {"name": "foreverbull-grafana-broker", "key": "token"}
    assert "value" not in grafana["GRAFANA_BROKER_TOKEN"]

    missing = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set",
        "broker.auth.enabled=true",
    )
    assert missing.returncode != 0
    assert _auth_failure(missing.stderr) == _MISSING_PUBLIC


_MISSING_PUBLIC = (
    "broker.auth.enabled is true, but the chart has no browser address for the broker. "
    "Set broker.auth.publicURL, for example https://fb.example.com, or set ingress.host to a DNS name."
)
_EMPTY_PROXIES = (
    "broker.auth.trustProxy is true, but broker.auth.trustedProxies is empty, so X-Forwarded-For would be "
    "taken from any client. Set broker.auth.trustedProxies to Traefik's in-cluster CIDR, for example 10.42.0.0/16."
)
_GITHUB_NEEDS_AUTH = (
    "broker.auth.github.enabled is true, but broker.auth.enabled is false. "
    "GitHub login needs authentication, so set broker.auth.enabled=true too."
)
_EMPTY_SECRET = (
    "broker.auth.github.enabled requires broker.auth.github.existingSecret, the Secret that holds the "
    "GitHub client id and secret. Create it as shown under Authentication in deploy/README.md, then set "
    "broker.auth.github.existingSecret to its name."
)
_EMPTY_REDIRECT = (
    "broker.auth.github.enabled requires broker.auth.github.redirectURL, the GitHub callback URL, "
    "for example https://fb.example.com/api/auth/github/callback."
)


def _world(entry: str) -> str:
    return (
        f'broker.auth.trustedProxies can\'t include "{entry}", because it matches every address. '
        "Set it to Traefik's in-cluster CIDR, for example 10.42.0.0/16."
    )


def _bad_proxy(entry: str) -> str:
    return (
        f'broker.auth.trustedProxies must be a comma-separated list of IP addresses or CIDRs, but "{entry}" isn\'t one.'
    )


def _grouped(*sentences: str) -> str:
    return "broker.auth settings can't be used:\n" + "\n".join(f"  {sentence}" for sentence in sentences)


def _auth_failure(stderr: str) -> str:
    lines = stderr.splitlines()
    for index, line in enumerate(lines):
        prefix = "Error: execution error at ("
        if line.startswith(prefix) and "): " in line:
            message = [line.split("): ", 1)[1]]
            for extra in lines[index + 1 :]:
                if extra.startswith("Use --debug") or extra == "":
                    break
                message.append(extra)
            return "\n".join(message)
    return stderr


def test_helm_auth_proxy_list_and_exact_refusals(chart: Path, tmp_path: Path):
    def values_render(text: str) -> subprocess.CompletedProcess[str]:
        path = tmp_path / "values.yaml"
        path.write_text(text)
        return _run_helm("template", "foreverbull", str(chart), "--namespace", "foreverbull", "-f", str(path))

    cleaned = values_render(
        "broker:\n  auth:\n    enabled: true\n    publicURL: https://fb.example.com\n"
        '    trustProxy: true\n    trustedProxies: " 10.42.0.0/16 , 10.0.0.5 ,2001:db8::/32 "\n'
    )
    assert cleaned.returncode == 0, cleaned.stderr
    broker = {item["name"]: item for item in _env_items(cleaned.stdout, "foreverbull")}
    assert broker["AUTH_TRUSTED_PROXIES"]["value"] == "10.42.0.0/16,10.0.0.5,2001:db8::/32"
    assert "AUTH_GITHUB_CLIENT_ID" not in broker
    grafana = {item["name"]: item for item in _env_items(cleaned.stdout, "grafana")}
    assert "GRAFANA_BROKER_TOKEN" not in grafana

    quiet = values_render(
        "broker:\n  auth:\n    enabled: true\n    publicURL: https://fb.example.com\n"
        '    trustProxy: false\n    trustedProxies: "10.42.0.0/16,10.0.0.8"\n'
    )
    assert quiet.returncode == 0, quiet.stderr
    names = {item["name"] for item in _env_items(quiet.stdout, "foreverbull")}
    assert "AUTH_PUBLIC_URL" in names
    for absent in ("AUTH_TRUST_PROXY", "AUTH_TRUSTED_PROXIES", "AUTH_GITHUB_CLIENT_ID", "AUTH_GITHUB_REDIRECT_URL"):
        assert absent not in names
    assert "GRAFANA_BROKER_TOKEN" not in {item["name"] for item in _env_items(quiet.stdout, "grafana")}

    kept = _run_helm(
        "template",
        "foreverbull",
        str(chart),
        "--namespace",
        "foreverbull",
        "--set",
        "broker.auth.enabled=true",
        "--set-string",
        "broker.auth.publicURL=https://fb.example.com",
        "--set",
        "broker.auth.trustProxy=true",
        "--set-string",
        "broker.auth.trustedProxies=0.0.0.0/1",
    )
    assert kept.returncode == 0, kept.stderr
    kept_env = {item["name"]: item for item in _env_items(kept.stdout, "foreverbull")}
    assert kept_env["AUTH_TRUSTED_PROXIES"]["value"] == "0.0.0.0/1"

    singles = [
        (["--set", "broker.auth.enabled=true"], _MISSING_PUBLIC),
        (
            ["--set", "broker.auth.enabled=true", "--set-string", "broker.auth.publicURL=https://fb.example.com:abc"],
            'broker.auth.publicURL must be an http or https origin, got "https://fb.example.com:abc"',
        ),
        (["--set", "broker.auth.trustProxy=true"], _EMPTY_PROXIES),
        (
            ["--set", "broker.auth.trustProxy=true", "--set-string", "broker.auth.trustedProxies=1.2.3.4/0"],
            _world("1.2.3.4/0"),
        ),
        (
            ["--set", "broker.auth.trustProxy=true", "--set-string", "broker.auth.trustedProxies=0::0/0"],
            _world("0::0/0"),
        ),
        (
            ["--set", "broker.auth.trustProxy=true", "--set-string", "broker.auth.trustedProxies=::0/0"],
            _world("::0/0"),
        ),
        (
            [
                "--set",
                "broker.auth.trustProxy=true",
                "--set-string",
                "broker.auth.trustedProxies=0:0:0:0:0:0:0:0/0",
            ],
            _world("0:0:0:0:0:0:0:0/0"),
        ),
        (
            ["--set", "broker.auth.trustProxy=true", "--set-string", "broker.auth.trustedProxies=10.0.0.1/0"],
            _world("10.0.0.1/0"),
        ),
        (["--set-string", "broker.auth.trustedProxies=999.1.1.1"], _bad_proxy("999.1.1.1")),
        (["--set-string", "broker.auth.trustedProxies=010.1.1.1/8"], _bad_proxy("010.1.1.1/8")),
        (["--set-string", "broker.auth.trustedProxies=abc:"], _bad_proxy("abc:")),
        (["--set-string", "broker.auth.trustedProxies=::::"], _bad_proxy("::::")),
        (
            [
                "--set",
                "broker.auth.github.enabled=true",
                "--set-string",
                "broker.auth.github.existingSecret=foreverbull-github-oauth",
                "--set-string",
                "broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback",
            ],
            _GITHUB_NEEDS_AUTH,
        ),
        (
            [
                "--set",
                "broker.auth.enabled=true",
                "--set-string",
                "broker.auth.publicURL=https://fb.example.com",
                "--set",
                "broker.auth.github.enabled=true",
                "--set-string",
                "broker.auth.github.redirectURL=https://fb.example.com/api/auth/github/callback",
            ],
            _EMPTY_SECRET,
        ),
        (
            [
                "--set",
                "broker.auth.enabled=true",
                "--set-string",
                "broker.auth.publicURL=https://fb.example.com",
                "--set",
                "broker.auth.github.enabled=true",
                "--set-string",
                "broker.auth.github.existingSecret=foreverbull-github-oauth",
            ],
            _EMPTY_REDIRECT,
        ),
    ]
    for args, expected in singles:
        result = _run_helm("template", "foreverbull", str(chart), "--namespace", "foreverbull", *args)
        assert result.returncode != 0
        assert _auth_failure(result.stderr) == expected

    comma_only = values_render('broker:\n  auth:\n    trustProxy: true\n    trustedProxies: ",,,"\n')
    assert comma_only.returncode != 0
    assert _auth_failure(comma_only.stderr) == _EMPTY_PROXIES

    grouped = values_render("broker:\n  auth:\n    enabled: true\n    trustProxy: true\n")
    assert grouped.returncode != 0
    assert _auth_failure(grouped.stderr) == _grouped(_EMPTY_PROXIES, _MISSING_PUBLIC)


def test_openfigi_key_comes_from_the_credentials_secret(chart: Path) -> None:
    values = (chart / "values.yaml").read_text(encoding="utf-8")
    assert "openfigi" not in values.lower()
    assert "OPENFIGI" not in values
    result = _run_helm("template", "foreverbull", str(chart), "--namespace", "foreverbull")
    assert result.returncode == 0, result.stderr
    docs = _load_docs(result.stdout)
    broker = next(doc for doc in _docs_of_kind(docs, "Deployment") if doc["metadata"]["name"] == "foreverbull")
    env = broker["spec"]["template"]["spec"]["containers"][0]["env"]
    found = next(item for item in env if item["name"] == "OPENFIGI_API_KEY")
    ref = found["valueFrom"]["secretKeyRef"]
    assert ref["name"] == "foreverbull-credentials"
    assert ref["key"] == "openfigi-api-key"
    assert ref["optional"] is True
    assert "value" not in found
