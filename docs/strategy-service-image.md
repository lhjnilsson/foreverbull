# Build a strategy service image

One path: build the image the broker interviews, get that tag onto the cluster, register it, then run it with `fbull`. Writing the algorithm file is [strategy-run-results.md](strategy-run-results.md). Installing the platform is [Your first backtest](../README.md#your-first-backtest) in the root README, through `fbenv start`.

## Conventions

- Commands for the checkout run from `client/` after `uv sync`, except `task`, which runs from the repository root.
- The image reference in the examples is `lhjnilsson/my-algo:local`, the same string as `fbull strategy version add --image` in the root README.
- The repository's own image is `ghcr.io/lhjnilsson/service:local`, built from `client/service/Dockerfile`.

## 1. The image

`client/service/Dockerfile` is the minimal image. The base is `python:3.12-slim-bookworm`. It installs the `foreverbull` wheel, copies one algorithm file, and runs the service process:

```dockerfile
# Local-only strategy service. Not published. The pod runs as uid 10001
# and the broker dials :50055. CI passes the wheel built in the same run.
FROM python:3.12-slim-bookworm

RUN groupadd --gid 10001 foreverbull \
 && useradd --uid 10001 --gid 10001 --create-home --home-dir /home/foreverbull --shell /usr/sbin/nologin foreverbull

ARG FB_WHEEL=dist/foreverbull-0.0.0-py3-none-any.whl
# pip rejects a wheel whose filename is not the package, version, and tags.
COPY ${FB_WHEEL} /tmp/foreverbull-0.0.0-py3-none-any.whl
RUN python -m venv /opt/foreverbull \
 && /opt/foreverbull/bin/pip install --no-cache-dir /tmp/foreverbull-0.0.0-py3-none-any.whl \
 && rm /tmp/foreverbull-0.0.0-py3-none-any.whl

COPY service/algorithm.py /app/algorithm.py

USER foreverbull
WORKDIR /app
ENV PATH=/opt/foreverbull/bin:$PATH \
    FOREVERBULL_ALGORITHM=/app/algorithm.py \
    PYTHONUNBUFFERED=1
EXPOSE 50055
CMD ["python", "-m", "foreverbull.service_server"]
```

The broker starts that container as uid 10001. The example creates the `foreverbull` account with that uid. `uv build` in `client/` writes `dist/foreverbull-0.0.0-py3-none-any.whl`, which is the default `FB_WHEEL`. The build context is `client/`, so `COPY service/algorithm.py` is `client/service/algorithm.py`.

That file is a module-level `Algorithm` whose function is `handle_data`. Replace the file, or change the `COPY` line to another path inside `client/`, and keep the destination `/app/algorithm.py` and `FOREVERBULL_ALGORITHM=/app/algorithm.py`. The limits on functions, names, and encoded size are in the root README under [Service registration](../README.md#service-registration).

From the repository root, this builds the repository tag:

```bash
task client:docker:service
```

That runs `uv build`, then `docker build -t ghcr.io/lhjnilsson/service:local -f service/Dockerfile .` in `client/`.

To tag the image the README registers, from `client/` once that wheel exists:

```bash
docker build -t lhjnilsson/my-algo:local -f service/Dockerfile .
```

## 2. The entrypoint

`CMD` is `python -m foreverbull.service_server`. The process listens on port 50055. The broker dials the pod IP on that port and calls `Worker.GetServiceInfo`. The response is the algorithm loaded from `FOREVERBULL_ALGORITHM`. That variable is set in the image. The broker's pod spec leaves it unset.

`FOREVERBULL_ALGORITHM` unset exits with `FOREVERBULL_ALGORITHM is not set, so this service has no algorithm to report.` A file that does not load exits with `Couldn't load the algorithm <path>: <error>`.

The same process serves the run. `ConfigureExecution` dials the broker's worker sockets. `RunExecution` handles requests until the process is stopped. The interview pod is stopped after the algorithm is stored. A strategy run starts another pod. A tag that ends in `:local` starts that tag. A remote image starts `repository@sha256:…` from the digest the check stored.

The broker sets `LOGLEVEL` on the pod from its own log level (`debug`, `info`, `warning`, or `error`). Any other value exits with `LOGLEVEL must be debug, info, warning, or error, but it's set to '<value>'.`

## 3. `:local` on Kind, and a remote tag

The pull policy is on the service pod the broker creates. A tag that ends in `:local` uses `PullIfNotPresent`. That includes `ghcr.io/lhjnilsson/service:local`. The node uses the image already loaded onto it. A pinned digest (`repository@sha256:…`) also uses `PullIfNotPresent`: the digest does not move, and the node pulls it only when it does not already have it. Any other tag uses `PullAlways`. The broker pulls that tag when a check starts the pod, so the check resolves the tag that is current. A run of a version that already has a digest does not start that tag.

`SERVICE_POD_PULL_POLICY` may be `Always`, `IfNotPresent`, or `Never`. That value replaces the rules above for every service pod. `Always` overrides a `:local` tag too, so Kind tries to pull a tag the cluster cannot pull. `Never` does not pull a pinned digest the node does not already have, so a fresh node fails the start. Any other value stops the broker. Helm `broker.services.pullPolicy` sets it. Empty leaves the variable unset. An air-gapped cluster that preloads images sets `Never` or `IfNotPresent`.

`VERSION=local` loads `ghcr.io/lhjnilsson/service:local` into the Kind cluster named `foreverbull`, together with the chart images. `fbenv create` and `fbenv update` do that load. Load `lhjnilsson/my-algo:local` with kind:

```bash
kind load docker-image lhjnilsson/my-algo:local --name foreverbull
```

After you rebuild a `:local` tag, load it again. `PullIfNotPresent` keeps the image already on the node. `VERSION=local uv run fbenv update` loads `ghcr.io/lhjnilsson/service:local` again and helm-upgrades with `--reuse-values`. `lhjnilsson/my-algo:local` is loaded with the `kind load` command above.

A remote cluster pulls on the node. Use a tag that does not end in `:local`, in the form `registry/name:tag`. From `client/`, build that tag and push it to the registry before you register it:

```bash
docker build -t registry/name:tag -f service/Dockerfile .
docker push registry/name:tag
```

`registry/name:tag` is the form the register error asks for. Its example, `ghcr.io/lhjnilsson/zipline:local`, ends in `:local`, so that reference uses `PullIfNotPresent`. A username or password in the reference is refused:

```text
The image reference has a username or password in it, so the service wasn't registered and nothing was stored. Remove them and use the plain image name, for example ghcr.io/lhjnilsson/zipline:local. A private registry's credentials belong in the cluster's registry setup, not in the image name. Then register the service again.
```

A tag the cluster cannot pull ends in `ERROR` with `Couldn't pull the image '<image>', so the service didn't start. Check the image name and tag, then register the service again with the right image.`

## 4. Register it and run it

Local `fbenv` sets `broker.services.start.enabled=true`. The chart default is false. While it is false, register stops with:

```text
This broker isn't set up to start services, so the service for image '<image>' wasn't registered. To allow it, set `broker.services.start.enabled: true` in the Helm values and upgrade the release, then register the service again.
```

On local Kind the page is [http://localhost:8080](http://localhost:8080). Open Services, choose New service, enter the image, and press `Register this image.` The status goes to `INTERVIEW`, then `READY` or `ERROR`. The check takes up to about 30 seconds after the image starts. The page shows the reason on `ERROR`.

`fbull service stop <image>` stops that image's running service. The service stays registered, with the algorithm it already has. A service that isn't running is left as it is:

```text
'<image>' isn't running, so it wasn't stopped. A READY or ERROR service only runs during a check or strategy run. If a check is in progress, the Services page shows INTERVIEW.
```

From `client/`:

```bash
uv run fbull service stop lhjnilsson/my-algo:local
```

A queued stop prints: `Stopping '<image>'. The service stays registered, with the algorithm it already has.`

foreverbull runs at most 8 service pods at once unless `broker.services.maxRunning` sets another whole number from 1 to 64. Register and refresh both refuse when that many are already up:

```text
foreverbull is already running its limit of 8 services, so the service for image '<image>' wasn't started. Stop one you aren't using with `fbull service stop <image>`, or wait until a running check or strategy run finishes, then start the service again.
```

Register the image on that page and wait until it shows `READY`. `fbull strategy version add` for an image that is not registered says:

```text
There's no service with image '<image>', so nothing was added to '<strategy>'. Register the image on the Services page, wait until it shows READY, then run `fbull strategy version add <strategy> --image <image>` again.
```

From `client/`, with a backtest already created (the quickstart stores `demo`):

```bash
uv run fbull strategy create mean-rev
uv run fbull strategy version add mean-rev --image lhjnilsson/my-algo:local
uv run fbull strategy experiment mean-rev --rev 1 --backtest demo
```

`--image` must be `READY` before the experiment. `--rev 1` is the revision `version add` just stored. `--backtest` is the name from `fbull backtest create`. The root README also shows `--backtest spy` and `--backtest eu-small` for other universes.

`version add` prints a `Version` table (ID, Strategy, Rev, Image, Created). The experiment prints a progress display, then an `Experiment` table.

## 5. What refresh keeps

Rebuild the same tag, load a `:local` tag again (or push a remote tag), then check the `READY` service:

```bash
uv run fbull service refresh lhjnilsson/my-algo:local
```

`fbull service refresh --help` says: `Check a READY service again after its image is rebuilt with the same tag.` and `Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved.` It also says `See docs/strategy-service-image.md in the foreverbull repository.`

The command prints: `Checking '<image>' again. The Services page shows INTERVIEW until the check finishes. Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. Wait until the Services page shows READY or ERROR.`

On the Services page a `READY` service has the button `Check this image again.` The note under it is: `Rebuild the image with the same tag first. Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. A new version uses the algorithm and the digest this check stores.`

### 📝 Pinned digest

Refresh keeps the service row. Before it stores the new definition, every strategy version that has no definition of its own is given a copy of the definition already on the service (function names, parameters, and defaults) and, when the service already has one, a copy of that digest. A version that already has a definition is not given a digest it did not have. The service then stores the definition the new image reported and the registry digest of the container that answered. A bare image ID is not that digest. A version you add after the check uses that stored definition and that digest.

A run starts `repository@sha256:…` from the version's digest, or from the service's digest when the version has no definition of its own. A version that already has a definition and no digest is refused, so it does not run a newer image. Checking the image again can't add a digest to that version. Add a new version and run that one. A tag that ends in `:local` has no registry digest, so the run keeps the tag and `PullIfNotPresent`. A remote image that does not report a registry digest fails the check and stores nothing. Experiment rows and their executions stay as they are.

A failed check ends in `ERROR`. Refresh from `ERROR` is refused:

```text
'<image>' is in ERROR, so it wasn't checked again. Read the reason on the Services page, fix the image, then register it again.
```

Registering that image again checks it once more. Registering an image that is already `READY` is refused:

```text
'<image>' is already registered and READY, so it wasn't registered again. To use it, run `fbull strategy version add <strategy> --image <image>`. To check a rebuilt image with this same tag, run `fbull service refresh <image>`.
```

A check that cannot be queued puts the row back to `READY` with the algorithm it already has:

```text
Couldn't queue the service for image '<image>' to be checked again, so it's still READY with the algorithm it already has. Check that foreverbull is running (for a local install, run `fbenv status`), then run `fbull service refresh <image>` again.
```
