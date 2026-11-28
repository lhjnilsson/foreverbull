# Product tests

> ✅ Pull requests run the smoke tier (`--smoke`). The nightly workflow runs every test and scenario on one fresh cluster at 05:23 UTC.

The suite lives in this directory. `tests/end_to_end/` is the Kind product flow: one `fbenv` install per pytest session, then `fbull` and the broker HTTP API. Feature files and step definitions share that session.

## Tiers

`--smoke` is a pytest option defined in `tests/conftest.py`. It runs tests and scenarios marked `smoke` and deselects the rest. A scenario is marked by a `@smoke` tag on the scenario. A pytest test uses `@pytest.mark.smoke`. The marker is registered in `tests/pytest.ini`.

| Example | Tier | Why |
| --- | --- | --- |
| The broker reports that it is healthy | smoke | One `GET /api/health`. No backtest and no second install. |
| The demo backtest trades and reports its return | smoke | Creates and runs `demo` once. Later smoke scenarios reuse that run. |
| The Grafana dashboards link to the foreverbull web page | smoke | The overview and execution dashboards use the page origin, and the placeholder is gone. |
| Remote gRPC over TLS through Traefik works | smoke | The broker answers a TLS dial through Traefik. |
| A stale bundle rebuilds exactly once | smoke | Marks the demo bundle stale, rebuilds on the next run, and does not rebuild on the run after that. |
| The broker keeps working through a Zipline restart | smoke | Restarts Zipline, runs `demo-restart`, and the broker pod set is unchanged. |
| A registered service becomes ready | nightly | `@xfail` with `strict=True`. Start and status are not implemented. The scenario fails until they are, and the suite fails once the scenario starts passing. |

Tag a scenario `@smoke` when it runs on the session cluster and a pull request should catch it breaking. Leave it untagged for the nightly run when it needs a second `fbenv` install or is expected to fail, like an `@xfail` scenario.

## Add a feature

1. Add a `.feature` file under `tests/end_to_end/features/`. `test_features.py` loads that directory.
2. Write the scenario in Given / When / Then. Start cluster scenarios with `Given foreverbull is running` so they use the session fixture.
3. Reuse a step whose wording already matches. Steps live in `tests/end_to_end/steps/`, one module per area (`api.py`, `backtest.py`, `service.py`, `cluster.py`, `grafana.py`, `tls.py`).
4. A new sentence needs a new step in the matching module, with a docstring that says what the step checks. Decorate it with `@given`, `@when` or `@then` from `pytest_bdd`, and use the sentence from the feature file without the keyword. To pass a value to a later step, set `target_fixture="name"`; the later step takes `name` as an argument. For a value in the sentence, use `parsers.parse('the service status is "{expected}"')`, as `steps/service.py` does. If you add a module, add it to `pytest_plugins` in `tests/conftest.py`.
5. Give the scenario a `@smoke` tag or leave it for the nightly run.
6. Run only your scenario while you work on it: `VERSION=local ECHO=true uv run pytest ../tests -vs -k "<words from the scenario title>" --inline-snapshot=report`.

`tests/end_to_end/conftest.py` holds the cluster and CLI fixtures, and `tests/conftest.py` holds `scenario_name`:

| Fixture | Scope | Role |
| --- | --- | --- |
| `kind_cluster` | session | `fbenv stop --remove --purge`, then `create` and `start` with `VERSION=local`, once per session. |
| `runner` | function | Typer runner. Prints stdout when `ECHO` is set. |
| `simple_algorithm` | function | Cookiecutter simple project (`crossover.py`, `backtest.yaml`). |
| `scenario_name` | function | The Gherkin scenario title, from `tests/conftest.py`. Shared steps use it as the snapshot key. |

Helpers that talk to kubectl, Zipline, and the broker live in `tests/end_to_end/cluster.py`. HTTP calls live in `tests/end_to_end/http_api.py`. The redacted run summary lives in `tests/end_to_end/summary.py`.

## Run locally

From `client/`, after `uv sync`. These are the same commands the Taskfile and CI use. `--inline-snapshot=report` compares snapshots and leaves the files unchanged.

Full suite, one Kind cluster, every scenario (nightly):

```bash
cd client
VERSION=local ECHO=true uv run pytest ../tests -vs --inline-snapshot=report
```

Smoke tier, the pull-request product-e2e job:

```bash
cd client
VERSION=local ECHO=true uv run pytest ../tests --smoke -vs --inline-snapshot=report
```

`task test:integration` from the repository root builds the local images and runs the full command.

Collection, without a cluster:

```bash
cd client
uv run pytest ../tests --collect-only -q
uv run pytest ../tests --collect-only -q --smoke
```

## Expected failures

`@xfail` on a scenario is applied in `pytest_bdd_apply_tag` as `pytest.mark.xfail(strict=True, raises=AssertionError)`. The service scenario is the example: it registers a service and requires status `READY`. Registration stores the image and does not start it, so the status stays `CREATED` and the scenario fails. Pytest reports that as an expected failure and the run stays green. `strict=True` means the run fails when the scenario passes, which is the signal that start and status exist and the tag should come off.

Every `@xfail` scenario gets the same reason, so put a `#` comment above the scenario in the feature file that says why it is expected to fail, as `service_ready.feature` does. Only a failed assertion counts as the expected failure (`raises=AssertionError`). Any other error, such as an unreachable broker, still fails the run.

The step reads the service once. It does not poll.

## Snapshots

`inline-snapshot` compares a value with `snapshot()`. A step that several scenarios share indexes the snapshot by the scenario title:

```python
assert health_body == snapshot({"The broker reports that it is healthy": {"ok": True}})[scenario_name]
```

`scenario_name` is the fixture in `tests/conftest.py`. A second scenario gets its own key in the same snapshot.

Because the key is the scenario title, renaming a scenario means renaming its key in the step's `snapshot()` too, or the step fails with a KeyError.

A long value, such as the redacted backtest summary, is stored with `external()` next to the step module under `__inline_snapshot__/`. Commit that file with the source. The summary keeps the finished line and the metric lines from a real demo run. Ids, the chart URL, and the progress line are removed first, and repeated spaces are collapsed so the console width does not change the text. Snapshot only values that come out the same on every run.

Record or refresh a value locally, from `client/`:

```bash
VERSION=local ECHO=true uv run pytest ../tests -vs --inline-snapshot=create
VERSION=local ECHO=true uv run pytest ../tests -vs --inline-snapshot=fix
VERSION=local ECHO=true uv run pytest ../tests -vs --inline-snapshot=review
```

Add `-k` with words from the scenario title to record one scenario without running the whole nightly suite.

`create` fills an empty `snapshot()` or `external()`. `fix` replaces a value that changed. `review` shows each change and asks before writing. Those three flags make the comparison succeed so the run can finish and write the files. Run the suite again with `--inline-snapshot=report` afterwards and commit the written source and any new `external()` files.

CI passes `--inline-snapshot=report`, which compares snapshots and fails on a mismatch or a missing snapshot without writing anything. When `CI` is set, `tests/conftest.py` stops the run before collection unless `--inline-snapshot` is `report` or `short-report`, so a job can't skip the comparison or rewrite snapshots. Run the create, fix and review commands above in a shell where `CI` is not set.
