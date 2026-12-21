"""Steps for the simple-template demo backtest, its bundle, and a Zipline restart."""

import json
import re

import pytest

from foreverbull import broker
from foreverbull_cli.bull.backtest import backtest as backtest_cli
from framework.asserting import assert_equal
from framework.asserting import cli_text
from framework.asserting import raise_shown
from framework.cli_run import describe_import
from framework.cli_run import import_timeout
from framework.cli_run import run_fbull
from framework.cluster import REPO_ROOT
from framework.cluster import assert_run_traded
from framework.cluster import bundle_state
from framework.cluster import execution_ids
from framework.cluster import pod_names
from framework.cluster import restart_zipline
from framework.cluster import session_ids
from framework.cluster import zipline_bundle
from framework.demo_checks import check_cash
from framework.demo_checks import check_fill_instruments
from framework.demo_checks import check_fills
from framework.demo_checks import check_metrics
from framework.demo_checks import check_returns
from framework.demo_checks import check_sessions
from framework.demo_record import load_backtest_record
from framework.demo_record import load_demo_record
from framework.demo_record import resolve_execution_id
from framework.execution_compare import period_mismatches
from framework.execution_compare import position_count
from framework.hold_checks import check_cash_identities
from framework.hold_checks import check_cited_dividends
from framework.hold_checks import check_dividend_credit
from framework.hold_checks import check_ex_date_note
from framework.hold_checks import check_return_gap
from framework.http_api import broker_call
from framework.messages import algorithm_import_sentence
from framework.summary import stable_run_summary
from inline_snapshot import external
from inline_snapshot import snapshot
from pytest_bdd import given
from pytest_bdd import then
from pytest_bdd import when


# The simple template's backtest name. One create per session.
DEMO_NAME = "demo"
FINISHED = "Backtest finished: demo · 2021-01-01 → 2021-03-31 · provider: yahoo"
RESTART_FINISHED = "Backtest finished: demo-restart · 2021-01-01 → 2021-03-31 · provider: yahoo"


class _DemoBacktest:
    """The one demo create and run, plus a crossover file that outlives the test."""

    def __init__(self, directory):
        self.directory = directory
        self.run = None
        self.crossover = None

    def ensure(self, runner, simple_paths):
        """Create and run `demo` on the first call. Later calls return that run."""
        if self.run is not None:
            return self.run
        crossover, backtest_file = simple_paths
        stored = self.directory / "crossover.py"
        stored.write_bytes(crossover.read_bytes())
        created = runner(backtest_cli, f"create --file {backtest_file}")
        assert created.exit_code == 0, created.output
        assert "Using provider: yahoo (from backtest.yaml)" in created.output
        run = runner(backtest_cli, f"run {DEMO_NAME} {stored}")
        assert run.exit_code == 0, run.output
        self.crossover = stored
        self.run = run
        return run


@pytest.fixture(scope="session")
def demo_backtest(tmp_path_factory, kind_cluster):
    """Session holder for the single demo backtest run."""
    del kind_cluster
    return _DemoBacktest(tmp_path_factory.mktemp("demo-backtest"))


@pytest.fixture
def simple_paths(simple_algorithm):
    """The simple project when the template step is not in the scenario."""
    return simple_algorithm


@given("a project made from the simple template", target_fixture="simple_paths")
def simple_crossover(simple_algorithm):
    """The cookiecutter simple project for this scenario."""
    return simple_algorithm


@given("the demo backtest has been run", target_fixture="demo_run")
def demo_has_been_run(runner, simple_paths, demo_backtest):
    """The session's one create and run of `demo`, shared with the first scenario."""
    return demo_backtest.ensure(runner, simple_paths)


@when("I create and run the demo backtest", target_fixture="demo_run")
def create_and_run_demo(runner, simple_paths, demo_backtest):
    """Create `demo` from the simple YAML and run crossover.py once per session."""
    return demo_backtest.ensure(runner, simple_paths)


@then("the backtest makes trades and reports its return")
def run_traded(runner, demo_run):
    """The first demo run traded, and its execution is readable through the broker."""
    output = demo_run.output
    assert FINISHED in output, output
    assert "Total return" in output
    assert "Price return" in output
    assert_run_traded(output)

    match = re.search(r"fbull backtest execution ([0-9a-f]+)", output)
    assert match is not None, output
    execution = runner(backtest_cli, f"execution {match.group(1)}")
    assert execution.exit_code == 0, execution.output
    assert "Portfolio" in execution.output
    assert "2021-" in execution.output


@then("the backtest summary shows the recorded demo results")
def summary_matches_snapshot(demo_run, scenario_name):
    """The redacted summary. Ids and the progress line are already gone.

    The text is large enough to live in an external file, keyed by the
    scenario title so another scenario can snapshot its own summary.
    """
    summary = stable_run_summary(demo_run.output)
    recorded = snapshot(
        {
            "The demo backtest trades and reports its return": external(
                "uuid:8973802d-5c45-42ec-b88a-2cabcb9f4c3f.txt"
            ),
        }
    )[scenario_name]
    assert_equal(summary, recorded)


@when("the stored bundle is marked stale")
def mark_bundle_stale(demo_backtest):
    """Replace the stored demo bundle with the pre-alignment shape."""
    assert demo_backtest.crossover is not None, "the demo backtest has not been run"
    zipline_bundle("stale", DEMO_NAME)
    assert_equal(bundle_state(DEMO_NAME), {"ingests": 1, "version": 0, "misaligned": True})


@when("I run the demo backtest again")
def run_demo_again(runner, demo_backtest):
    """Run the existing demo backtest. Create is not called again."""
    demo_backtest.executions_before_rerun = execution_ids(DEMO_NAME)
    result = runner(backtest_cli, f"run {DEMO_NAME} {demo_backtest.crossover}")
    assert result.exit_code == 0, result.output
    assert FINISHED in result.output, result.output
    assert_run_traded(result.output)
    demo_backtest.rerun = result
    demo_backtest.executions_after_rerun = execution_ids(DEMO_NAME)


@then("the two demo runs have identical periods and transactions")
def demo_runs_match(demo_backtest):
    """The session's first demo execution and this When's execution, field for field.

    The ids recorded around the When are what show create was not called:
    the rerun adds one execution of demo and does not print a create line.
    """
    before = tuple(demo_backtest.executions_before_rerun)
    after = tuple(demo_backtest.executions_after_rerun)
    added = [item for item in after if item not in before]
    if demo_backtest.run is None or demo_backtest.rerun is None:
        raise AssertionError("the demo backtest has not been run twice")
    if "Using provider:" in demo_backtest.rerun.output:
        raise AssertionError(demo_backtest.rerun.output)
    if len(added) != 1 or len(after) != len(before) + 1:
        raise_shown(f"{before} -> {after}", "one new demo execution")
        return
    first_id = resolve_execution_id(demo_backtest.run.output, list(before))
    second_id = resolve_execution_id(demo_backtest.rerun.output, list(after))
    if second_id != added[0] or first_id == second_id or first_id not in before:
        raise_shown(f"first {first_id} second {second_id} added {added}", "the first run and this rerun")
        return
    print(f"compared {first_id} with rerun {second_id}; create was not called")
    _execution, left_periods, _functions, _provider = broker.backtest.get_execution(first_id)
    _execution, right_periods, _functions, _provider = broker.backtest.get_execution(second_id)
    print(
        f"GetExecution positions stored: {position_count(left_periods)} and {position_count(right_periods)}"
    )
    mismatch = period_mismatches(list(left_periods), list(right_periods))
    if mismatch is not None:
        raise_shown(mismatch, "identical periods")
        return
    output = zipline_bundle("compare", first_id, second_id)
    last = ""
    for line in output.splitlines():
        stripped = line.strip()
        if not stripped:
            continue
        # The count is printed before "pass". The last line stays the verdict.
        if stripped.startswith("positions:"):
            print(stripped)
        last = stripped
    if last != "pass":
        raise_shown(output, "pass")


@then("the bundle is rebuilt once")
def bundle_rebuilt_once():
    """The run after the stale mark wrote a second, aligned ingest."""
    assert_equal(bundle_state(DEMO_NAME), {"ingests": 2, "version": 1, "misaligned": False})


@then("the bundle is not rebuilt")
def bundle_not_rebuilt():
    """That aligned ingest is still the latest, so the run did not add a third."""
    assert_equal(bundle_state(DEMO_NAME), {"ingests": 2, "version": 1, "misaligned": False})


@when("Zipline restarts", target_fixture="broker_pods_before_restart")
def zipline_restarts():
    """Record the broker pods, then roll Zipline and wait until the old pod is gone."""
    broker_pods = pod_names("foreverbull")
    restart_zipline()
    return broker_pods


@when("I create and run a backtest named demo-restart", target_fixture="restart_run")
def create_and_run_demo_restart(runner, simple_paths):
    """Create demo-restart from a copy of the simple YAML and run it."""
    crossover, backtest_file = simple_paths
    restarted = backtest_file.with_name("restart.yaml")
    text = backtest_file.read_text(encoding="utf-8")
    renamed = text.replace("name: demo", "name: demo-restart", 1)
    if renamed == text:
        raise AssertionError("backtest.yaml has no `name: demo` line to copy into restart.yaml")
    restarted.write_text(renamed, encoding="utf-8")
    created = runner(backtest_cli, f"create --file {restarted}")
    assert created.exit_code == 0, created.output
    run = runner(backtest_cli, f"run demo-restart {crossover}")
    assert run.exit_code == 0, run.output
    return run


@then("the demo-restart backtest finishes")
def demo_restart_finishes(restart_run):
    """The run printed the finished line for demo-restart."""
    assert RESTART_FINISHED in restart_run.output, restart_run.output


@then("the broker pods haven't restarted")
def broker_pods_unchanged(broker_pods_before_restart):
    """The broker pod set is the one recorded before the Zipline rollout."""
    assert pod_names("foreverbull") == broker_pods_before_restart, "the broker restarted during the Zipline rollout"


@when("I read the demo run's periods, fills and bars", target_fixture="demo_record")
def read_demo_record(demo_backtest):
    """The session's first demo execution, its periods, and the pod JSON.

    The execution id is the short id the run printed, resolved the same
    way cluster.py resolves it. The pod reads the results object named
    by that id.
    """
    if demo_backtest.run is None:
        raise AssertionError("the demo backtest has not been run")
    return load_demo_record(demo_backtest.run.output)


@then("the demo run's cash and value add up every session")
def demo_cash_adds_up(demo_record):
    """I1 through I5, the opening account, the ending value, and sizing."""
    check_cash(demo_record)


@then("the demo run's total and price returns follow from its value and dividends")
def demo_returns_follow(demo_record):
    """Total, price and daily return, and dividend cash on the ex-date."""
    check_returns(demo_record)


@then("the demo run's metrics match a recomputation from its daily returns")
def demo_metrics_match(demo_record):
    """Sharpe, Sortino, drawdown, alpha, beta and the benchmark, by session."""
    check_metrics(demo_record)


@then("the demo run has one period per NYSE session")
def demo_sessions_match(demo_record):
    """The stored dates are the XNYS sessions, and the first session has no fill."""
    check_sessions(demo_record)


@then("the demo run's stored fills carry instrument ids and the ticker on that day")
def demo_fills_carry_instrument_ids(demo_record):
    """Each stored fill has the instrument and the ticker on that day.

    symbol_on_day may differ from the bundle ticker when the name changed.
    """
    check_fill_instruments(demo_record)


@then("the demo run's fills come on the next session at the close with slippage")
def demo_fills_match(demo_record):
    """Each order fills on the next close at the bundle close plus slippage."""
    check_fills(demo_record)


# Buy and hold over the same dates as the simple template. Its own backtest,
# so it does not reuse the demo execution.
HOLD_NAME = "hold"
_HOLD_DIR = REPO_ROOT / "tests" / "e2e" / "algorithms"
HOLD_ALGO = _HOLD_DIR / "buy_and_hold.py"
HOLD_YAML = _HOLD_DIR / "hold.yaml"
HOLD_FINISHED = "Backtest finished: hold · 2021-01-01 → 2021-03-31 · provider: yahoo"


class _HoldBacktest:
    """The one hold create and run."""

    def __init__(self):
        self.run = None

    def ensure(self, runner):
        """Create and run `hold` on the first call. Later calls return that run."""
        if self.run is not None:
            return self.run
        created = runner(backtest_cli, f"create --file {HOLD_YAML}")
        assert created.exit_code == 0, created.output
        assert "Using provider: yahoo (from hold.yaml)" in created.output, created.output
        run = runner(backtest_cli, f"run {HOLD_NAME} {HOLD_ALGO}")
        assert run.exit_code == 0, run.output
        assert HOLD_FINISHED in run.output, run.output
        self.run = run
        return run


@pytest.fixture(scope="session")
def hold_backtest(kind_cluster):
    """Session holder for the single hold backtest run."""
    del kind_cluster
    return _HoldBacktest()


@given("a buy-and-hold project over the demo dates")
def buy_and_hold_project():
    """The hold algorithm and the YAML with the demo dates and universe."""
    if not HOLD_ALGO.is_file() or not HOLD_YAML.is_file():
        raise AssertionError("the buy-and-hold algorithm or its YAML is missing")


@when("I create and run the hold backtest", target_fixture="hold_record")
def create_and_run_hold(runner, hold_backtest):
    """Create `hold` from its YAML and run the one-shot buy-and-hold once."""
    run = hold_backtest.ensure(runner)
    return load_backtest_record(HOLD_NAME, run.output)


@then("the stored AAPL and MSFT dividends match the cited Q1 2021 values")
def stored_dividends_match_cited(hold_record):
    """Bundle payouts and the dividends API equal the cited ex-dates and amounts."""
    status, body = broker_call("GET", f"/api/backtests/{HOLD_NAME}/dividends")
    if status != 200:
        raise_shown(f"{status}\n{body}", "200 and the cited dividends")
        return
    try:
        parsed = json.loads(body)
    except json.JSONDecodeError as exc:
        raise AssertionError(f"the dividends response is not JSON: {exc}") from exc
    if not isinstance(parsed, list):
        raise_shown(type(parsed).__name__, "a list of dividends")
        return
    check_cited_dividends(hold_record["pod"]["dividends"], parsed)


@then("dividends are credited on each ex-date from the shares held at the previous close")
def dividends_credited_from_previous_close(hold_record):
    """The ex-date cash uses the shares from the run's own fills."""
    check_dividend_credit(hold_record)


@then("the hold run's cash identities include the dividend cash")
def hold_cash_identities(hold_record):
    """I1, I2, and I3, with the dividend change in capital used and starting cash."""
    check_cash_identities(hold_record)


@then("the hold run's total return exceeds its price return by the dividend cash")
def hold_return_gap(hold_record):
    """Total minus price is the dividend cash over the starting capital."""
    check_return_gap(hold_record)


@then("the backtest summary shows the ex-date dividend note")
def hold_summary_notes_the_ex_date(hold_record):
    """The run output contains the ex-date sentence."""
    check_ex_date_note(hold_record["output"])


# The import that describe_import runs. The sentence uses that exception.
_BROKEN_SOURCE = "import not_a_real_module_bdd\n"


def _stored_run(name: str) -> tuple[tuple[str, ...], tuple[str, ...]]:
    """Execution ids and session ids. A refused run must leave both unchanged."""
    return execution_ids(name), session_ids(name)


@when("I run the demo backtest with an algorithm file whose import fails", target_fixture="import_attempt")
def run_broken_import(demo_backtest, tmp_path, nothing_saved):
    """fbull backtest run on a file whose import raises.

    The demo backtest already exists, so the command reaches the loader.
    The sentence is filled from that file and from the command typed here.
    """
    del demo_backtest
    path = tmp_path / "broken_algorithm.py"
    path.write_text(_BROKEN_SOURCE, encoding="utf-8")
    line, exception_type, message = describe_import(path)
    command = f"fbull backtest run {DEMO_NAME} {path}"
    sentence = algorithm_import_sentence(str(path), line, exception_type, message, command)
    nothing_saved.capture(_stored_run(DEMO_NAME))
    completed = run_fbull(
        ["backtest", "run", DEMO_NAME, str(path)],
        env={"HOME": str(tmp_path), "FOREVERBULL_BROKER_ADDRESS": "localhost:50055"},
        timeout=import_timeout(),
    )
    return {
        "exit_code": completed.returncode,
        "stdout": completed.stdout,
        "stderr": completed.stderr,
        "sentence": sentence,
        "read_stored": lambda: _stored_run(DEMO_NAME),
    }


@then("the run fails because the algorithm couldn't be loaded")
def run_fails_because_the_algorithm_could_not_be_loaded(import_attempt):
    """Exit 1, and the whole import sentence on stderr. Stdout is not the error."""
    raise_shown(import_attempt["exit_code"], 1)
    raise_shown(cli_text(import_attempt["stderr"]), import_attempt["sentence"])


@then("the refused run saved nothing")
def refused_run_saved_nothing(nothing_saved, import_attempt):
    """No execution and no session was stored by the refused run."""
    try:
        nothing_saved.assert_unchanged(import_attempt["read_stored"]())
    except AssertionError as exc:
        print(str(exc))
        raise
