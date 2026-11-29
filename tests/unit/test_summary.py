"""Redaction of a backtest run summary. No cluster."""

from framework.summary import stable_run_summary


def test_stable_summary_drops_ids_and_keeps_the_metric_lines():
    raw = (
        "execution, : 100% (61 of 61 steps done)\r"
        "✔ Backtest finished: demo · 2021-01-01 → 2021-03-31 · provider: yahoo\n"
        "\n"
        "  Start         $100,000.00  End                    $94,591.32\n"
        "  Total return        -5.4%  Benchmark (SPY) total       +5.9%\n"
        "  Price return        -5.4%  Benchmark (SPY) price       +5.6%\n"
        "  Sharpe              -2.02  Sortino                     -2.37\n"
        "  Max drawdown        -6.8%  Active days              12 of 61\n"
        "\n"
        "  Dividends paid on the ex-date: the cash lands then, not on the pay date.\n"
        "\n"
        "  Details: uv run fbull backtest execution 6e433940\n"
        "  Charts:  http://localhost:3000/d/ee9ep4jxtwkcgf?var-execution=6e433940-68a9-44b0-ba83-93123afeaabc\n"
    )
    assert stable_run_summary(raw) == (
        "✔ Backtest finished: demo · 2021-01-01 → 2021-03-31 · provider: yahoo\n"
        "Start $100,000.00 End $94,591.32\n"
        "Total return -5.4% Benchmark (SPY) total +5.9%\n"
        "Price return -5.4% Benchmark (SPY) price +5.6%\n"
        "Sharpe -2.02 Sortino -2.37\n"
        "Max drawdown -6.8% Active days 12 of 61\n"
        "Dividends paid on the ex-date: the cash lands then, not on the pay date.\n"
    )
