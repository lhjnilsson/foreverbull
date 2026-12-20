import assert from "node:assert/strict";
import { test } from "node:test";
import { hasStoredDate } from "./equity.ts";
import {
  CLOSE_ON_DROP_CREATE_HELP,
  CLOSE_ON_DROP_LABEL,
  closeOnDropValue,
  dataSourceValue,
  formatDrawdown,
  formatPercent,
  formatRatio,
  formatUsd,
  runSummary,
  missingFieldsMessage,
  NOTICE_MARK,
  noticeLines,
  noTradesLine,
  resultCard,
  runDetailsLine,
  SHORT_EXECUTION_ID_LENGTH,
} from "./result-card.ts";
import type { ExecutionResult } from "./types.ts";

// Protojson with EmitDefaultValues: every non-optional scalar is present,
// unset optional ratios and benchmark return are absent.
function period(day: number, fields: Partial<ExecutionResult>): ExecutionResult {
  return {
    date: { year: 2024, month: 1, day },
    portfolioValue: 0,
    longsCount: 0,
    shortsCount: 0,
    startingValue: 0,
    endingValue: 0,
    startingCash: 0,
    maxDrawdown: 0,
    algorithmPeriodReturn: 0,
    ...fields,
  };
}

function cells(load: ReturnType<typeof resultCard>): string[][] {
  assert.ok(load?.ok, "expected a card");
  return load.card.rows.map((row) => row.map((cell) => `${cell.label}=${cell.value}`));
}

test("the card prints the CLI golden row from the first open and the last stored period", () => {
  const first = period(2, {
    startingCash: 100_000,
    startingValue: 0,
    portfolioValue: 101_000,
    endingValue: 50_000,
    algorithmPeriodReturn: 0.01,
    maxDrawdown: -0.01,
    sharpe: 9,
  });
  const heldShort = period(3, { shortsCount: 1 });
  const last = period(4, {
    startingCash: 40_000,
    startingValue: 62_000,
    endingValue: 90_000,
    portfolioValue: 104_200,
    algorithmPeriodReturn: 0.042,
    maxDrawdown: -0.068,
    sharpe: 1.35,
    sortino: 1.1,
    benchmarkPeriodReturn: 0.031,
    longsCount: 2,
  });
  const load = resultCard({ stored: [first, heldShort, last], benchmark: "SPY", provider: "yahoo" });
  assert.deepEqual(cells(load), [
    ["Start=$100,000.00", "End=$104,200.00"],
    ["Return=+4.2%", "Benchmark (SPY)=+3.1%"],
    ["Data source=yahoo"],
    ["Sharpe=1.35", "Sortino=1.10"],
    ["Max drawdown=-6.8%", "Active days=2 of 3"],
  ]);
  assert.ok(load?.ok);
  assert.equal(load.card.noTrades, undefined);
});

test("a tradeless run keeps zeros, dashes for ratios, and the No trades lines", () => {
  const stored = [period(2, { startingCash: 100_000, portfolioValue: 100_000 }), period(3, { portfolioValue: 100_000 })];
  const load = resultCard({ stored, benchmark: "", provider: "stooq" });
  assert.deepEqual(cells(load), [
    ["Start=$100,000.00", "End=$100,000.00"],
    ["Return=+0.0%", "Benchmark=not set"],
    ["Data source=stooq"],
    ["Sharpe=-", "Sortino=-"],
    ["Max drawdown=0.0%", "Active days=0 of 2"],
  ]);
  assert.ok(load?.ok);
  assert.deepEqual(load.card.noTrades, [
    "No trades: the strategy held no position on any of the 2 trading days.",
    "Return and drawdown stay at 0 and Sharpe and Sortino are not defined.",
  ]);
});

test("a one-day run with no trades uses the singular", () => {
  const load = resultCard({ stored: [period(2, { startingCash: 1_000 })], benchmark: "", provider: "yahoo" });
  assert.ok(load?.ok);
  assert.deepEqual(load.card.noTrades, [
    "No trades: the strategy held no position on its 1 trading day.",
    "Return and drawdown stay at 0 and Sharpe and Sortino are not defined.",
  ]);
  assert.equal(noTradesLine(1), "No trades: the strategy held no position on its 1 trading day.");
  assert.equal(noTradesLine(2), "No trades: the strategy held no position on any of the 2 trading days.");
  assert.equal(noTradesLine(250), "No trades: the strategy held no position on any of the 250 trading days.");
});

test("a stored zero ratio prints and a set benchmark without a return is not available", () => {
  const stored = [period(2, { startingCash: 1_000, sharpe: 0, longsCount: 1 })];
  const rows = cells(resultCard({ stored, benchmark: "QQQ", provider: "alpaca" }));
  assert.deepEqual(rows[1], ["Return=+0.0%", "Benchmark (QQQ)=not available"]);
  assert.deepEqual(rows[2], ["Data source=alpaca"]);
  assert.deepEqual(rows[3], ["Sharpe=0.00", "Sortino=-"]);
});

test("no stored session day is no card, not a card of zeros", () => {
  const emptyJoin = { ...period(2, {}), date: { year: 1, month: 1, day: 1 } };
  assert.equal(resultCard({ stored: [emptyJoin].filter(hasStoredDate), benchmark: "", provider: "yahoo" }), undefined);
  assert.equal(resultCard({ stored: [], benchmark: "", provider: "yahoo" }), undefined);
});

test("a missing or non-finite printed field is refused and named", () => {
  const broken = period(2, { startingCash: 1_000 });
  delete broken.algorithmPeriodReturn;
  delete broken.shortsCount;
  broken.maxDrawdown = Number.NaN;
  assert.deepEqual(resultCard({ stored: [broken], benchmark: "", provider: "yahoo" }), {
    ok: false,
    message:
      "Couldn't show this run's result: the stored result is missing the return, max drawdown " +
      "and number of short positions. " +
      "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
  });
});

test("the missing list names one, two, or three fields without an Oxford comma", () => {
  const tail = " Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.";
  assert.equal(
    missingFieldsMessage(["algorithmPeriodReturn"]),
    "Couldn't show this run's result: the stored result is missing the return." + tail,
  );
  assert.equal(
    missingFieldsMessage(["algorithmPeriodReturn", "maxDrawdown"]),
    "Couldn't show this run's result: the stored result is missing the return and max drawdown." + tail,
  );
  assert.equal(
    missingFieldsMessage(["algorithmPeriodReturn", "maxDrawdown", "shortsCount"]),
    "Couldn't show this run's result: the stored result is missing the return, max drawdown " +
      "and number of short positions." +
      tail,
  );
});

test("every required field has a provisional name", () => {
  assert.equal(
    missingFieldsMessage([
      "startingCash",
      "startingValue",
      "portfolioValue",
      "algorithmPeriodReturn",
      "maxDrawdown",
      "longsCount",
      "shortsCount",
    ]),
    "Couldn't show this run's result: the stored result is missing the starting cash, " +
      "starting value of positions, ending portfolio value, return, max drawdown, number of long positions " +
      "and number of short positions. " +
      "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
  );
});

test("the data source names the execution's provider and never guesses one", () => {
  assert.equal(dataSourceValue("yahoo"), "yahoo");
  assert.equal(dataSourceValue("stooq"), "stooq");
  assert.equal(dataSourceValue("alpaca"), "alpaca");
  assert.equal(dataSourceValue(""), "not recorded");
  assert.equal(dataSourceValue("polygon"), "polygon");
});

test("the runs list uses the card formatters and a dash for an unset figure", () => {
  assert.deepEqual(runSummary({ sharpe: 1.35, maxDrawdown: -0.068, portfolioValue: 104_200 }), {
    sharpe: "Sharpe 1.35",
    maxDrawdown: "Max drawdown -6.8%",
    endValue: "End value $104,200.00",
  });
  assert.deepEqual(runSummary({ sharpe: 0, maxDrawdown: 0, portfolioValue: 0 }), {
    sharpe: "Sharpe 0.00",
    maxDrawdown: "Max drawdown 0.0%",
    endValue: "End value $0.00",
  });
  assert.deepEqual(runSummary({ maxDrawdown: Number.NaN }), {
    sharpe: "Sharpe -",
    maxDrawdown: "Max drawdown -",
    endValue: "End value -",
  });
  assert.deepEqual(runSummary(undefined), {
    sharpe: "Sharpe -",
    maxDrawdown: "Max drawdown -",
    endValue: "End value -",
  });
});

test("formatting matches the CLI helpers", () => {
  assert.equal(formatPercent(0.042), "+4.2%");
  assert.equal(formatPercent(-0.01), "-1.0%");
  assert.equal(formatPercent(0), "+0.0%");
  assert.equal(formatPercent(-0), "-0.0%");
  assert.equal(formatDrawdown(0), "0.0%");
  assert.equal(formatDrawdown(-0.0001), "0.0%");
  assert.equal(formatDrawdown(-0.068), "-6.8%");
  assert.equal(formatUsd(104_200), "$104,200.00");
  assert.equal(formatUsd(100_000.126), "$100,000.13");
  assert.equal(formatUsd(0), "$0.00");
  assert.equal(formatUsd(-0), "$0.00");
  assert.equal(formatUsd(-12.3), "-$12.30");
  assert.equal(formatRatio(1.35), "1.35");
  assert.equal(formatRatio(-0), "-0.00");
});

// Exact binary ties. Python keeps the even digit; JS toFixed would round
// 1.125 to 1.13 and 0.0025 (as a percent) to +0.3%. 1.005, 2.675, and 0.015
// are the stored doubles just off a tie, where toFixed still disagrees.
test("exact binary ties round half to even, the same strings as the CLI", () => {
  assert.equal(formatRatio(1.125), "1.12");
  assert.equal(formatRatio(-1.125), "-1.12");
  assert.equal(formatRatio(1.135), "1.14");
  assert.equal(formatRatio(-1.135), "-1.14");
  assert.equal(formatRatio(100.5), "100.50");
  assert.equal(formatRatio(-100.5), "-100.50");
  assert.equal(formatRatio(2.675), "2.67");
  assert.equal(formatRatio(0.015), "0.01");
  assert.equal(formatPercent(0.0025), "+0.2%");
  assert.equal(formatPercent(-0.0025), "-0.2%");
  assert.equal(formatDrawdown(-0.0025), "-0.2%");
  assert.equal(formatDrawdown(-0.00125), "-0.1%");
  assert.equal(formatUsd(1.125), "$1.12");
  assert.equal(formatUsd(-1.125), "-$1.12");
  assert.equal(formatUsd(1.135), "$1.14");
  assert.equal(formatUsd(100.5), "$100.50");
  assert.equal(formatUsd(100_000.125), "$100,000.12");
  assert.equal(formatUsd(-100_000.125), "-$100,000.12");
  assert.equal(formatUsd(1.005), "$1.00");
  assert.equal(formatUsd(2.675), "$2.67");
  assert.equal(formatUsd(0.015), "$0.01");
  const stored = [
    period(2, {
      startingCash: 100_000,
      portfolioValue: 100_000.125,
      algorithmPeriodReturn: 0.0025,
      maxDrawdown: -0.0025,
      sharpe: 1.125,
      sortino: -1.135,
      longsCount: 1,
    }),
  ];
  assert.deepEqual(cells(resultCard({ stored, benchmark: "", provider: "yahoo" })), [
    ["Start=$100,000.00", "End=$100,000.12"],
    ["Return=+0.2%", "Benchmark=not set"],
    ["Data source=yahoo"],
    ["Sharpe=1.12", "Sortino=-1.14"],
    ["Max drawdown=-0.2%", "Active days=1 of 1"],
  ]);
});

test("the runs list matches the card on a tie: one drawdown decimal and a dollar end value", () => {
  assert.deepEqual(runSummary({ sharpe: 1.125, maxDrawdown: -0.0025, portfolioValue: 100_000.125 }), {
    sharpe: "Sharpe 1.12",
    maxDrawdown: "Max drawdown -0.2%",
    endValue: "End value $100,000.12",
  });
  assert.deepEqual(runSummary({ sharpe: -1.125, maxDrawdown: -0.068, portfolioValue: -1.125 }), {
    sharpe: "Sharpe -1.12",
    maxDrawdown: "Max drawdown -6.8%",
    endValue: "End value -$1.12",
  });
  assert.deepEqual(runSummary({ sharpe: 1.135, maxDrawdown: -0.00125, portfolioValue: 1.135 }), {
    sharpe: "Sharpe 1.14",
    maxDrawdown: "Max drawdown -0.1%",
    endValue: "End value $1.14",
  });
});

test("a total-return run shows total and price return with the CLI labels", () => {
  const first = period(2, { startingCash: 100_000, portfolioValue: 100_000 });
  const last = period(4, {
    portfolioValue: 112_812.4,
    algorithmPeriodReturn: 0.128124,
    priceReturn: 0.111963,
    maxDrawdown: -0.05,
    sharpe: 1.2,
    sortino: 1.0,
    benchmarkPeriodReturn: 0.0912,
    benchmarkPriceReturn: 0.0805,
    longsCount: 1,
  });
  const load = resultCard({
    stored: [first, last],
    benchmark: "SPY",
    provider: "yahoo",
    returnBasis: "RETURN_BASIS_TOTAL",
    foreignDividendsGross: 2,
  });
  assert.deepEqual(cells(load), [
    ["Start=$100,000.00", "End=$112,812.40"],
    ["Total return=+12.8%", "Benchmark (SPY) total=+9.1%"],
    ["Price return=+11.2%", "Benchmark (SPY) price=+8.1%"],
    ["Data source=yahoo"],
    ["Sharpe=1.20", "Sortino=1.00"],
    ["Max drawdown=-5.0%", "Active days=1 of 2"],
  ]);
  assert.ok(load?.ok);
  assert.deepEqual(load.card.notes, [
    "Dividends paid on the ex-date: the cash lands then, not on the pay date.",
    "2 foreign dividends booked gross, before withholding.",
  ]);
});

test("an adjusted-close run labels the return and notes dividends inside prices", () => {
  const first = period(2, { startingCash: 100_000, portfolioValue: 100_000 });
  const last = period(4, {
    portfolioValue: 110_000,
    algorithmPeriodReturn: 0.1,
    maxDrawdown: -0.02,
    longsCount: 1,
  });
  const load = resultCard({
    stored: [first, last],
    benchmark: "SPY",
    provider: "stooq",
    returnBasis: "RETURN_BASIS_ADJUSTED_CLOSE",
  });
  assert.deepEqual(cells(load), [
    ["Start=$100,000.00", "End=$110,000.00"],
    ["Adjusted-close return=+10.0%", "Benchmark (SPY)=not available"],
    ["Data source=stooq"],
    ["Sharpe=-", "Sortino=-"],
    ["Max drawdown=-2.0%", "Active days=1 of 2"],
  ]);
  assert.ok(load?.ok);
  assert.deepEqual(load.card.notes, [
    "Adjusted-close return (dividends inside prices): no dividends were booked as cash.",
  ]);
});

test("one foreign dividend uses the singular note", () => {
  const stored = [period(2, { startingCash: 1_000, portfolioValue: 1_000, longsCount: 1 })];
  const load = resultCard({
    stored,
    benchmark: "SPY",
    provider: "yahoo",
    returnBasis: "RETURN_BASIS_TOTAL",
    foreignDividendsGross: 1,
  });
  assert.ok(load?.ok);
  assert.deepEqual(load.card.notes, [
    "Dividends paid on the ex-date: the cash lands then, not on the pay date.",
    "1 foreign dividend booked gross, before withholding.",
  ]);
});

test("a total-return run with no benchmark says the benchmark is not set", () => {
  const stored = [
    period(2, { startingCash: 1_000, portfolioValue: 1_000 }),
    period(4, {
      portfolioValue: 1_100,
      algorithmPeriodReturn: 0.1,
      priceReturn: 0.08,
      maxDrawdown: -0.01,
      longsCount: 1,
    }),
  ];
  const rows = cells(
    resultCard({ stored, benchmark: "", provider: "alpaca", returnBasis: "RETURN_BASIS_TOTAL" }),
  );
  assert.deepEqual(rows[1], ["Total return=+10.0%", "Benchmark total=not set"]);
  assert.deepEqual(rows[2], ["Price return=+8.0%", "Benchmark price=not set"]);
});

test("a legacy run keeps the plain return and has no dividend notes", () => {
  const stored = [period(2, { startingCash: 1_000, portfolioValue: 1_050, algorithmPeriodReturn: 0.05, longsCount: 1 })];
  const load = resultCard({
    stored,
    benchmark: "SPY",
    provider: "yahoo",
    returnBasis: "RETURN_BASIS_UNSPECIFIED",
  });
  assert.deepEqual(cells(load)[1], ["Return=+5.0%", "Benchmark (SPY)=not available"]);
  assert.ok(load?.ok);
  assert.equal(load.card.notes, undefined);
});

const LEFT_OUT = "1 symbol was delisted after its last price on 2026-03-31 and was left out: ABC.";
const LEFT_OUT_XYZ = "2 symbols were delisted after their last price on 2026-04-30 and were left out: DEF, GHI.";
const LEFT_OUT_THIRD = "1 symbol was delisted after its last price on 2026-05-29 and was left out: JKL.";
const EXECUTION_ID = "01234567-89ab-cdef-0123-456789abcdef";

test("a finished run shows the stored notices and the CLI details line", () => {
  const stored = [period(2, { startingCash: 1_000, longsCount: 1 })];
  const load = resultCard({
    stored,
    benchmark: "",
    provider: "yahoo",
    notices: [LEFT_OUT, "  ", LEFT_OUT_XYZ],
    executionId: EXECUTION_ID,
  });
  assert.ok(load?.ok);
  assert.equal(NOTICE_MARK, "⚠ ");
  assert.equal(SHORT_EXECUTION_ID_LENGTH, 8);
  assert.deepEqual(load.card.notices, [`⚠ ${LEFT_OUT}`, `⚠ ${LEFT_OUT_XYZ}`]);
  assert.equal(load.card.details, "Details: uv run fbull backtest execution 01234567");
});

test("three notice dates stay the stored lines, and a blank id prints no details line", () => {
  assert.deepEqual(noticeLines([LEFT_OUT, LEFT_OUT_XYZ, LEFT_OUT_THIRD, ""]), [
    `⚠ ${LEFT_OUT}`,
    `⚠ ${LEFT_OUT_XYZ}`,
    `⚠ ${LEFT_OUT_THIRD}`,
  ]);
  assert.deepEqual(noticeLines(undefined), []);
  assert.equal(runDetailsLine(undefined), undefined);
  assert.equal(runDetailsLine("   "), undefined);
  assert.equal(runDetailsLine("abc"), "Details: uv run fbull backtest execution abc");
  const stored = [period(2, { startingCash: 1_000, longsCount: 1 })];
  const load = resultCard({ stored, benchmark: "", provider: "yahoo", notices: ["", "   "] });
  assert.ok(load?.ok);
  assert.equal(load.card.notices, undefined);
  assert.equal(load.card.details, undefined);
});

test("an ETF run shows close on universe drop as on or off", () => {
  assert.equal(CLOSE_ON_DROP_LABEL, "Close on universe drop");
  assert.equal(closeOnDropValue(true), "on");
  assert.equal(closeOnDropValue(false), "off");
  assert.equal(
    CLOSE_ON_DROP_CREATE_HELP,
    "Closes held positions at that session's close when a symbol leaves the universe. This is set when you create the backtest and can't be changed later.",
  );
  const stored = [period(2, { startingCash: 1_000, longsCount: 1 })];
  const on = cells(resultCard({ stored, benchmark: "", provider: "yahoo", closeOnUniverseDrop: true }));
  assert.deepEqual(on[3], ["Close on universe drop=on"]);
  const off = cells(resultCard({ stored, benchmark: "", provider: "yahoo", closeOnUniverseDrop: false }));
  assert.deepEqual(off[3], ["Close on universe drop=off"]);
  const hidden = cells(resultCard({ stored, benchmark: "", provider: "yahoo" }));
  assert.equal(hidden.some((row) => row.join(" ").includes("Close on universe drop")), false);
});
