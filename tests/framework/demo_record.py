"""The demo run's stored periods and the JSON the Zipline pod prints."""

import json
import re

from foreverbull import broker
from foreverbull.pb.foreverbull.backtest.v1 import execution_pb
from foreverbull.pb.pb_utils import from_proto_date_to_pydate

from framework.cluster import zipline_bundle


# The same prefix the summary prints and cluster.py resolves to one execution.
_EXECUTION_ID = re.compile(r"fbull backtest execution ([0-9a-f]+)")
_REQUIRED = (
    "results_object",
    "transactions",
    "orders",
    "bars",
    "worker_closes",
    "worker_closes_error",
    "dividends",
    "sessions",
    "spy_start_date",
)
_OPTIONAL_PERIOD = (
    "sharpe",
    "sortino",
    "benchmark_volatility",
    "benchmark_period_return",
    "benchmark_price_return",
    "alpha",
    "beta",
    "algo_volatility",
)


def resolve_execution_id(output: str, ids: list[str]) -> str:
    """The one execution whose id starts with the short id in the run output.

    This is the resolution in cluster.py: the printed prefix, then the
    stored id that starts with it, and more than one match fails.
    """
    match = _EXECUTION_ID.search(output)
    if match is None:
        raise AssertionError(output)
    prefix = match.group(1)
    found = [item for item in ids if item.startswith(prefix)]
    if len(found) != 1:
        raise AssertionError(str(found))
    return found[0]


def parse_pod_json(output: str) -> dict:
    """The last JSON object the pod printed. Anything else fails the step."""
    lines = [line for line in output.splitlines() if line.strip()]
    if not lines:
        raise AssertionError("the pod printed no JSON")
    try:
        parsed = json.loads(lines[-1])
    except json.JSONDecodeError as exc:
        raise AssertionError(f"the pod JSON could not be read: {exc}\n{output}") from exc
    if not isinstance(parsed, dict):
        raise AssertionError(f"the pod JSON is {type(parsed).__name__}, want an object")
    missing = [key for key in _REQUIRED if key not in parsed]
    if missing:
        raise AssertionError(f"the pod JSON has no {', '.join(missing)}")
    if parsed["results_object"] != "Storage.from_environment":
        raise AssertionError(str(parsed["results_object"]))
    return parsed


def _optional(period: execution_pb.Period, name: str):
    if not period.has_field(name):
        return None
    return float(getattr(period, name))


def period_rows(periods: list[execution_pb.Period]) -> list[dict]:
    """One dict per stored period, in session order. A repeated date fails."""
    rows = []
    for period in periods:
        if period.date is None:
            raise AssertionError("a period has no date")
        row = {
            "date": from_proto_date_to_pydate(period.date).isoformat(),
            "ending_cash": float(period.ending_cash),
            "starting_cash": float(period.starting_cash),
            "capital_used": float(period.capital_used),
            "dividends_earned": float(period.dividends_earned),
            "portfolio_value": float(period.portfolio_value),
            "long_value": float(period.long_value),
            "short_value": float(period.short_value),
            "starting_value": float(period.starting_value),
            "shorts_count": int(period.shorts_count),
            "longs_count": int(period.longs_count),
            "gross_leverage": float(period.gross_leverage),
            "algorithm_period_return": float(period.algorithm_period_return),
            "price_return": float(period.price_return),
            "returns": float(period.returns),
            "max_drawdown": float(period.max_drawdown),
        }
        for name in _OPTIONAL_PERIOD:
            row[name] = _optional(period, name)
        rows.append(row)
    rows.sort(key=lambda item: item["date"])
    dates = [item["date"] for item in rows]
    if len(dates) != len(set(dates)):
        raise AssertionError(f"a session is stored twice: {dates}")
    return rows


def load_backtest_record(name: str, output: str) -> dict:
    """Periods from the broker and the pod JSON for the run printed in output.

    The execution is the one whose id starts with the short id in that
    output. A later run of the same backtest does not change which one.
    """
    ids = [item.id for item in broker.backtest.list_executions(name)]
    execution_id = resolve_execution_id(output, ids)
    _execution, periods, _functions, _provider = broker.backtest.get_execution(execution_id)
    pod_output = zipline_bundle("run", name, execution_id)
    pod = parse_pod_json(pod_output)
    print(f"results object read through {pod['results_object']}")
    if pod["worker_closes_error"]:
        print(f"worker closes: {pod['worker_closes_error']}")
    else:
        print(f"worker closes: {len(pod['worker_closes'])} ohlc rows")
    basis = _execution.return_basis
    return {
        "execution_id": execution_id,
        "basis": basis.name if hasattr(basis, "name") else str(basis),
        "periods": period_rows(list(periods)),
        "pod": pod,
        "output": output,
    }


def load_demo_record(output: str) -> dict:
    """Periods from the broker and the pod JSON for the run's first execution."""
    return load_backtest_record("demo", output)
