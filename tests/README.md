# Product tests

> ✅ Pull requests run the smoke tier (`--smoke`). The nightly workflow runs every test and scenario on one fresh cluster at 05:23 UTC.

The suite lives in this directory. `tests/e2e/` is the Kind product flow: one `fbenv` install per pytest session, then `fbull` and the broker HTTP API. Feature files and step definitions share that session. `tests/unit/` checks the framework and does not start a cluster.

| Path | Role |
| --- | --- |
| `tests/features/` | Gherkin, one directory per area. |
| `tests/steps/` | Step definitions, one module per domain. |
| `tests/framework/` | kubectl, HTTP, TLS, the run summary, and assertion helpers. |
| `tests/e2e/` | Session cluster fixtures and the module that loads the features. |
| `tests/unit/` | Collection, snapshot mode, and the helpers. No Kind. |

## Tiers

`--smoke` is a pytest option defined in `tests/conftest.py`. It runs tests and scenarios marked `smoke` and deselects the rest. A scenario is marked by a `@smoke` tag on the scenario. A pytest test uses `@pytest.mark.smoke`. The marker is registered in `tests/pytest.ini`.

| Example | Tier | Why |
| --- | --- | --- |
| The broker reports that it is healthy | smoke | One `GET /api/health`. No backtest and no second install. |
| The demo backtest trades and reports its return | smoke | Creates and runs `demo` once. Later smoke scenarios reuse that run. |
| The demo run's cash and value add up every session | smoke | Reads that run. Cash, value and sizing identities. |
| The demo run's total and price returns follow from its value and dividends | smoke | Total, price and daily return, and dividend cash on the ex-date. |
| The demo run's metrics match a recomputation from its daily returns | smoke | Volatility, Sharpe, Sortino, drawdown, alpha, beta and the benchmark. |
| The demo run has one period per NYSE session | smoke | The stored dates are the XNYS sessions in the demo window. |
| The demo run's fills come on the next session at the close with slippage | smoke | Next-session fills, slippage, commission and the volume cap. An order on the last session stays open. |
| The Grafana dashboards link to the foreverbull web page | smoke | The overview and execution dashboards use the page origin, and the placeholder is gone. |
| Remote gRPC over TLS through Traefik works | smoke | The broker answers a TLS dial through Traefik. |
| A stale bundle rebuilds exactly once | smoke | Marks the demo bundle stale, rebuilds on the next run, and does not rebuild on the run after that. |
| The broker keeps working through a Zipline restart | smoke | Restarts Zipline, runs `demo-restart`, and the broker pod set is unchanged. |
| A registered service becomes ready | nightly | `@xfail` with `strict=True`, reason `observed: a registered service stays stuck in CREATED and never starts`. |
| A service with a bad image goes to ERROR with a clear reason | nightly | `@xfail` with `strict=True`, same stuck-in-CREATED bug. The step expects status ERROR. |
| Signing in when the broker doesn't answer says foreverbull couldn't be reached | smoke | `fbull login` against a closed port. Exit 1 and one sentence. No second install. |
| Running a backtest whose algorithm file can't be imported says which line failed | nightly | `@xfail_import_traceback`. The file is loaded only after a session opens, and the CLI prints a traceback. |
| Listing backtests when the broker doesn't answer says foreverbull couldn't be reached | nightly | `@xfail_unreachable_traceback`. `fbull backtest list` dials ListBacktests and does not create a backtest. It is not login. |

Tag a scenario `@smoke` when it runs on the session cluster and a pull request should catch it breaking. Leave it untagged for the nightly run when it needs a second `fbenv` install or is expected to fail, like an `@xfail` scenario. There is no `@nightly` marker.

## Add a feature

1. Add a `.feature` file under `tests/features/<area>/`. `tests/e2e/test_features.py` loads that tree.
2. Write the scenario in Given / When / Then. Start cluster scenarios with `Given foreverbull is running` so they use the session fixture.
3. Reuse a step whose wording already matches. Steps live in `tests/steps/`, one module per domain (`broker.py`, `tls.py`, `backtest.py`, `grafana.py`, `service.py`, and `cluster.py` for the shared cluster step).

| Feature | Step module |
| --- | --- |
| `broker/broker_api.feature` | `steps/broker.py` |
| `broker/grpc_tls.feature` | `steps/tls.py` |
| `backtest/demo_backtest.feature` | `steps/backtest.py` |
| `grafana/grafana.feature` | `steps/grafana.py` |
| `service/service_ready.feature` | `steps/service.py` |
| `broker/broker_unreachable.feature` | `steps/broker.py` |
| `backtest/algorithm_import.feature` | `steps/backtest.py` |

4. A new sentence needs a new step in the matching module, with a docstring that says what the step checks. Decorate it with `@given`, `@when` or `@then` from `pytest_bdd`, and use the sentence from the feature file without the keyword. To pass a value to a later step, set `target_fixture="name"`; the later step takes `name` as an argument. For a value in the sentence, use `parsers.parse('the service status is "{expected}"')`, as `steps/service.py` does. If you add a module, add it to `pytest_plugins` in `tests/conftest.py`.
5. Give the scenario a `@smoke` tag or leave it for the nightly run.
6. Run only your scenario while you work on it: `VERSION=local ECHO=true uv run pytest ../tests/e2e -vs -k "<words from the scenario title>" --inline-snapshot=report`.

`tests/e2e/conftest.py` holds the cluster and CLI fixtures, and `tests/conftest.py` holds `scenario_name`. The `nothing_saved` row comes from `tests/framework/asserting.py`:

| Fixture | Scope | Role |
| --- | --- | --- |
| `kind_cluster` | session | `fbenv stop --remove --purge`, then `create` and `start` with `VERSION=local`, once per session. |
| `runner` | function | Typer runner. Prints stdout when `ECHO` is set. |
| `simple_algorithm` | function | Cookiecutter simple project (`crossover.py`, `backtest.yaml`). |
| `scenario_name` | function | The Gherkin scenario title, from `tests/conftest.py`. Shared steps use it as the snapshot key. |
| `nothing_saved` | function | Capture a stored value before a refused call. See Conventions. |

Helpers that talk to kubectl, Zipline, and the broker live in `tests/framework/cluster.py`. HTTP calls live in `tests/framework/http_api.py`. The redacted run summary lives in `tests/framework/summary.py`. TLS lives in `tests/framework/grpc_tls.py`. Comparisons live in `tests/framework/asserting.py`. `tests/e2e/zipline_bundle.py` is the file piped into the Zipline pod. `run` prints the execution's stored result, bundle bars, dividends and XNYS sessions as JSON.

## Conventions

Every new scenario follows two rules:

- An error scenario checks the exit code and the whole message. `assert_message` compares the full text and shows what it saw against what it wanted; a check that the message only contains a phrase doesn't count. For the CLI, the whole message is the error text the user reads, with ANSI codes and Typer's `Error` panel border stripped, compared in full (not a substring).
- A refusal Then also checks that nothing was saved. Capture the stored value before the call with the `nothing_saved` fixture, then call `assert_unchanged` on the value read after the call. `assert_nothing_saved(before, after)` is the same check when the step already holds both values.

A value in the sentence uses `parsers.parse`, as the service-status step does. The smoke scenarios stay scenarios. A Scenario Outline would add an example suffix to the collected node id.

An outline is for a later scenario that repeats one sentence over a table. This example is not a feature in the suite yet:

```gherkin
Scenario Outline: A deploy names the missing trading profile
  Given a strategy with a version
  When I deploy it with the trading profile "<profile>"
  Then the deploy fails with the message "There's no trading profile named '<profile>', so the deployment wasn't started. Check the name against the trading profiles set up for foreverbull, then deploy again."
  And nothing was saved

  Examples:
    | profile         |
    | no-such-profile |
```

## Run locally

From `client/`, after `uv sync`. These are the same commands the Taskfile and CI use. `--inline-snapshot=report` compares snapshots and leaves the files unchanged.

Full suite, one Kind cluster, every scenario (nightly):

```bash
cd client
VERSION=local ECHO=true uv run pytest ../tests/e2e -vs -rxX --inline-snapshot=report
```

Smoke tier, the pull-request product-e2e job:

```bash
cd client
VERSION=local ECHO=true uv run pytest ../tests/e2e --smoke -vs --inline-snapshot=report
```

Framework checks, no cluster. This is what `python-lint-unit-tests` runs:

```bash
cd client
uv run pytest ../tests/unit --inline-snapshot=report
```

`task test:integration` from the repository root builds the local images and runs the full e2e command.

Collection, without a cluster:

```bash
cd client
uv run pytest ../tests/e2e --collect-only -q
uv run pytest ../tests/e2e --collect-only -q --smoke
```

## Expected failures

Each tag in the table below is applied in `pytest_bdd_apply_tag` as `pytest.mark.xfail(strict=True, raises=AssertionError)`. The service scenarios are the example: each registers a service and requires a later status. Registration stores the image and does not start it, so the status stays `CREATED` and the scenario fails. Pytest reports that as an expected failure and the run stays green. `strict=True` means the run fails when the scenario passes, which is the signal that the tag should come off.

Each tag has its own reason. `@xfail` is for the service scenarios. A different bug gets its own tag.

| Tag | Reason |
| --- | --- |
| `@xfail` | `observed: a registered service stays stuck in CREATED and never starts` |
| `@xfail_import_traceback` | `observed: a failing algorithm import prints a rich traceback ending in ModuleNotFoundError: No module named 'not_a_real_module_bdd' from exec_module instead of a sentence` |
| `@xfail_unreachable_traceback` | `observed: fbull backtest list exits 1 with empty stdout and a rich traceback on stderr ending in StatusCode.UNAVAILABLE, failed to connect to all addresses, Connection refused` |

Put a `#` comment above the scenario in the feature file that says what was observed and what the step expected, as `service_ready.feature` does. Only a failed assertion counts as the expected failure (`raises=AssertionError`). Any other error, such as the broker being down when a step calls it, still fails the run.

The status step polls for 30 seconds. A read error fails the step at once. When the time is up, the step names the last status it saw and how long it waited.

## Snapshots

`inline-snapshot` compares a value with `snapshot()`. A step that several scenarios share indexes the snapshot by the scenario title:

```python
recorded = snapshot({"The broker reports that it is healthy": {"ok": True}})[scenario_name]
assert_equal(health_body, recorded)
```

`scenario_name` is the fixture in `tests/conftest.py`. A second scenario gets its own key in the same snapshot.

Because the key is the scenario title, renaming a scenario means renaming its key in the step's `snapshot()` too, or the step fails with a KeyError.

A long value, such as the redacted backtest summary, is stored with `external()` next to the step module under `__inline_snapshot__/`. Commit that file with the source. The summary keeps the finished line and the metric lines from a real demo run. Ids, the chart URL, and the progress line are removed first, and repeated spaces are collapsed so the console width does not change the text. Snapshot only values that come out the same on every run.

Record or refresh a value locally, from `client/`:

```bash
VERSION=local ECHO=true uv run pytest ../tests/e2e -vs --inline-snapshot=create
VERSION=local ECHO=true uv run pytest ../tests/e2e -vs --inline-snapshot=fix
VERSION=local ECHO=true uv run pytest ../tests/e2e -vs --inline-snapshot=review
```

Add `-k` with words from the scenario title to record one scenario without running the whole nightly suite.

`create` fills an empty `snapshot()` or `external()`. `fix` replaces a value that changed. `review` shows each change and asks before writing. Those three flags make the comparison succeed so the run can finish and write the files. Run the suite again with `--inline-snapshot=report` afterwards and commit the written source and any new `external()` files.

CI passes `--inline-snapshot=report`, which compares snapshots and fails on a mismatch or a missing snapshot without writing anything. When `CI` is set, `tests/conftest.py` stops the run before collection unless `--inline-snapshot` is `report` or `short-report`, so a job can't skip the comparison or rewrite snapshots. Run the create, fix and review commands above in a shell where `CI` is not set.
