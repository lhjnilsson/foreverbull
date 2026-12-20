import type { ExecutionResult, ReturnBasis } from "./types";

// The result card reads the same stored periods and prints the same strings
// as the `fbull backtest run` summary, so one execution shows one set of
// numbers on every surface. Grafana's overview uses the same field map.

export type CardCell = {
  label: string;
  value: string;
};

export type ResultCard = {
  // Pairs in the CLI order: Start · End, return · benchmark (total and price
  // when the run booked dividends), Data source, Sharpe · Sortino,
  // Max drawdown · Active days.
  rows: CardCell[][];
  // Set when no stored session held a long or a short.
  noTrades?: string[];
  // Same dividend notes the CLI prints under the metrics table.
  notes?: string[];
  // Stored run notices, each with the CLI's warning mark. The CLI folds
  // three or more dates only when it prints; these stay the stored lines.
  notices?: string[];
  // The CLI's Details command for this execution.
  details?: string;
};

export type ResultCardLoad = { ok: true; card: ResultCard } | { ok: false; message: string };

export type ResultCardInput = {
  // Stored session days only (hasStoredDate), oldest first.
  stored: readonly ExecutionResult[];
  benchmark: string;
  provider: string;
  // Set only for an ETF universe. A symbol-list run leaves it out.
  closeOnUniverseDrop?: boolean;
  // What the run's return measures. Missing means a legacy run.
  returnBasis?: ReturnBasis;
  foreignDividendsGross?: number;
  // Execution.notices, as the broker stored them.
  notices?: readonly string[];
  // Full execution id. The Details line prints the same eight-character prefix as the CLI.
  executionId?: string;
};

// Python's fixed format rounds half to even. `toFixed` and `toLocaleString`
// round half away from zero, so an exact tie such as 1.125 is 1.13 from
// `toFixed` and 1.12 from the CLI. Scale the exact binary value and break a
// tie on the even digit. A non-finite value keeps `toFixed`; stored metrics
// are finite.

const F64_FRACTION_BITS = 52;
const F64_EXPONENT_BIAS = 1023;

function isNegative(value: number): boolean {
  return value < 0 || Object.is(value, -0);
}

function exactNonNegativeRatio(abs: number): { numerator: bigint; denominator: bigint } {
  if (abs === 0) return { numerator: 0n, denominator: 1n };
  const view = new DataView(new ArrayBuffer(8));
  view.setFloat64(0, abs);
  const hi = BigInt(view.getUint32(0));
  const lo = BigInt(view.getUint32(4));
  const bits = (hi << 32n) | lo;
  const exponentBits = Number((bits >> BigInt(F64_FRACTION_BITS)) & 0x7ffn);
  const fraction = bits & ((1n << BigInt(F64_FRACTION_BITS)) - 1n);
  let mantissa: bigint;
  let power: number;
  if (exponentBits === 0) {
    mantissa = fraction;
    power = 1 - F64_EXPONENT_BIAS - F64_FRACTION_BITS;
  } else {
    mantissa = fraction | (1n << BigInt(F64_FRACTION_BITS));
    power = exponentBits - F64_EXPONENT_BIAS - F64_FRACTION_BITS;
  }
  if (power >= 0) return { numerator: mantissa << BigInt(power), denominator: 1n };
  return { numerator: mantissa, denominator: 1n << BigInt(-power) };
}

function roundHalfEvenQuotient(numerator: bigint, denominator: bigint): bigint {
  const quotient = numerator / denominator;
  const remainder = numerator % denominator;
  const twice = remainder * 2n;
  if (twice < denominator) return quotient;
  if (twice > denominator) return quotient + 1n;
  if ((quotient & 1n) === 0n) return quotient;
  return quotient + 1n;
}

function scaledHalfEven(value: number, digits: number): bigint {
  const { numerator, denominator } = exactNonNegativeRatio(Math.abs(value));
  const scale = 10n ** BigInt(digits);
  return roundHalfEvenQuotient(numerator * scale, denominator);
}

function groupThousands(whole: string): string {
  const groups: string[] = [];
  for (let end = whole.length; end > 0; end -= 3) {
    groups.push(whole.slice(Math.max(0, end - 3), end));
  }
  return groups.reverse().join(",");
}

function unsignedFixed(value: number, digits: number, grouping: boolean): string {
  if (!Number.isFinite(value)) return Math.abs(value).toFixed(digits);
  const raw = scaledHalfEven(value, digits).toString().padStart(digits + 1, "0");
  const whole = raw.slice(0, raw.length - digits);
  const fraction = raw.slice(raw.length - digits);
  const head = grouping ? groupThousands(whole) : whole;
  return `${head}.${fraction}`;
}

// Zipline reports returns as fractions, so 0.042 prints as +4.2%.
export function formatPercent(fraction: number): string {
  const percent = fraction * 100;
  const sign = isNegative(percent) ? "-" : "+";
  return `${sign}${unsignedFixed(percent, 1, false)}%`;
}

// Drawdown is at most zero, so 0 prints as 0.0% rather than +0.0%.
export function formatDrawdown(fraction: number): string {
  const percent = fraction * 100;
  if (Number.isFinite(percent) && scaledHalfEven(percent, 1) === 0n) return "0.0%";
  const sign = isNegative(percent) ? "-" : "";
  return `${sign}${unsignedFixed(percent, 1, false)}%`;
}

// Portfolio dollars: two decimals and thousands separators. A minus sits before the dollar sign.
export function formatUsd(amount: number): string {
  const text = unsignedFixed(amount, 2, true);
  if (amount < 0) return `-$${text}`;
  return `$${text}`;
}

// A missing ratio stays a dash. A stored 0 is a real ratio and prints as 0.00.
export function formatRatio(ratio: number | undefined): string {
  if (typeof ratio !== "number" || !Number.isFinite(ratio)) return "-";
  const sign = isNegative(ratio) ? "-" : "";
  return `${sign}${unsignedFixed(ratio, 2, false)}`;
}

// Unset drawdown and end value stay dashes. A stored 0 is a real figure.
export function formatOptionalDrawdown(fraction: number | undefined): string {
  if (typeof fraction !== "number" || !Number.isFinite(fraction)) return "-";
  return formatDrawdown(fraction);
}

export function formatOptionalUsd(amount: number | undefined): string {
  if (typeof amount !== "number" || !Number.isFinite(amount)) return "-";
  return formatUsd(amount);
}

export type RunSummary = {
  sharpe: string;
  maxDrawdown: string;
  endValue: string;
};

// The runs list's one line, in the card's case. End value is the last
// period's portfolio value, the same figure the card labels End.
export function runSummary(
  result: Pick<ExecutionResult, "sharpe" | "maxDrawdown" | "portfolioValue"> | undefined,
): RunSummary {
  return {
    sharpe: `Sharpe ${formatRatio(result?.sharpe)}`,
    maxDrawdown: `Max drawdown ${formatOptionalDrawdown(result?.maxDrawdown)}`,
    endValue: `End value ${formatOptionalUsd(result?.portfolioValue)}`,
  };
}

function benchmarkLabel(benchmark: string): string {
  return benchmark ? `Benchmark (${benchmark})` : "Benchmark";
}

function benchmarkValue(benchmark: string, value: number | undefined): string {
  if (!benchmark) return "not set";
  if (typeof value !== "number") return "not available";
  return formatPercent(value);
}

function benchmarkCell(benchmark: string, last: ExecutionResult): CardCell {
  return { label: benchmarkLabel(benchmark), value: benchmarkValue(benchmark, last.benchmarkPeriodReturn) };
}

// Same labels as the CLI metrics table for a total-return run.
function returnRows(benchmark: string, last: ExecutionResult, basis: ReturnBasis | undefined): CardCell[][] {
  const algorithm = formatPercent(last.algorithmPeriodReturn ?? 0);
  switch (basis) {
    case "RETURN_BASIS_TOTAL":
      return [
        [
          { label: "Total return", value: algorithm },
          { label: `${benchmarkLabel(benchmark)} total`, value: benchmarkValue(benchmark, last.benchmarkPeriodReturn) },
        ],
        [
          { label: "Price return", value: formatPercent(last.priceReturn ?? 0) },
          { label: `${benchmarkLabel(benchmark)} price`, value: benchmarkValue(benchmark, last.benchmarkPriceReturn) },
        ],
      ];
    case "RETURN_BASIS_ADJUSTED_CLOSE":
      return [[{ label: "Adjusted-close return", value: algorithm }, benchmarkCell(benchmark, last)]];
    default:
      return [[{ label: "Return", value: algorithm }, benchmarkCell(benchmark, last)]];
  }
}

// The provider copied onto the execution, not the backtest's current one:
// a backtest can change provider after the run. Values are the --provider
// names the CLI prints, so an unrecognised one is shown as stored.
export function dataSourceValue(provider: string): string {
  // Executions created before the provider column have none stored.
  if (provider === "") return "not recorded";
  return provider;
}

// A session is active when its close still holds a long or a short.
function positionHeld(period: ExecutionResult): boolean {
  return (period.longsCount ?? 0) !== 0 || (period.shortsCount ?? 0) !== 0;
}

// Every field the card prints, with the name the error line uses for it.
const fieldNames = {
  startingCash: "starting cash",
  startingValue: "starting value of positions",
  portfolioValue: "ending portfolio value",
  algorithmPeriodReturn: "return",
  maxDrawdown: "max drawdown",
  longsCount: "number of long positions",
  shortsCount: "number of short positions",
} as const;

export type RequiredField = keyof typeof fieldNames;

const requiredFirst: readonly RequiredField[] = ["startingCash", "startingValue"];
const requiredLast: readonly RequiredField[] = ["portfolioValue", "algorithmPeriodReturn", "maxDrawdown"];
const requiredEach: readonly RequiredField[] = ["longsCount", "shortsCount"];

function finite(value: unknown): boolean {
  return typeof value === "number" && Number.isFinite(value);
}

// Every field the card prints must be a stored finite number. A missing one
// is named instead of printed as 0, so a broken row never reads as a flat run.
function missingFields(stored: readonly ExecutionResult[]): RequiredField[] {
  const first = stored[0];
  const last = stored[stored.length - 1];
  const missing = new Set<RequiredField>();
  for (const field of requiredFirst) if (!first || !finite(first[field])) missing.add(field);
  for (const field of requiredLast) if (!last || !finite(last[field])) missing.add(field);
  for (const period of stored) {
    for (const field of requiredEach) if (!finite(period[field])) missing.add(field);
  }
  return [...missing];
}

// "A", "A and B", "A, B and C": no comma before the last name.
function joinNames(names: readonly string[]): string {
  if (names.length <= 1) return names.join("");
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

export function missingFieldsMessage(fields: readonly RequiredField[]): string {
  const names = joinNames(fields.map((field) => fieldNames[field]));
  return (
    `Couldn't show this run's result: the stored result is missing the ${names}. ` +
    "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
  );
}

// The mark `fbull backtest run` prints in front of a stored notice.
export const NOTICE_MARK = "⚠ ";

// The CLI's short id. `fbull backtest execution` accepts this prefix.
export const SHORT_EXECUTION_ID_LENGTH = 8;

// One line per stored notice. A blank line is not a notice. The CLI folds
// three or more dates only when it prints; the card shows the stored lines,
// because "Run with --verbose" names a flag this page does not have.
export function noticeLines(notices: readonly string[] | undefined): string[] {
  if (!notices) return [];
  const lines: string[] = [];
  for (const notice of notices) {
    if (notice.trim() === "") continue;
    lines.push(`${NOTICE_MARK}${notice}`);
  }
  return lines;
}

export function runDetailsLine(executionId: string | undefined): string | undefined {
  const id = executionId?.trim() ?? "";
  if (id === "") return undefined;
  return `Details: uv run fbull backtest execution ${id.slice(0, SHORT_EXECUTION_ID_LENGTH)}`;
}

export function noTradesLine(dayCount: number): string {
  if (dayCount === 1) return "No trades: the strategy held no position on its 1 trading day.";
  return `No trades: the strategy held no position on any of the ${dayCount} trading days.`;
}


const EX_DATE_NOTE = "Dividends paid on the ex-date: the cash lands then, not on the pay date.";
const ADJUSTED_CLOSE_NOTE = "Adjusted-close return (dividends inside prices): no dividends were booked as cash.";

// Same notes the CLI prints under the metrics table.
function cardNotes(returnBasis: ReturnBasis | undefined, foreignDividendsGross: number | undefined): string[] {
  switch (returnBasis) {
    case "RETURN_BASIS_TOTAL": {
      const notes = [EX_DATE_NOTE];
      const foreign = foreignDividendsGross ?? 0;
      if (foreign === 1) notes.push("1 foreign dividend booked gross, before withholding.");
      if (foreign > 1) notes.push(`${foreign} foreign dividends booked gross, before withholding.`);
      return notes;
    }
    case "RETURN_BASIS_ADJUSTED_CLOSE":
      return [ADJUSTED_CLOSE_NOTE];
    default:
      return [];
  }
}

export function closeOnDropValue(on: boolean): "on" | "off" {
  return on ? "on" : "off";
}

export const CLOSE_ON_DROP_LABEL = "Close on universe drop";

export const CLOSE_ON_DROP_CREATE_HELP =
  "Closes held positions at that session's close when a symbol leaves the universe. This is set when you create the backtest and can't be changed later.";

export function resultCard({
  stored,
  benchmark,
  provider,
  closeOnUniverseDrop,
  returnBasis,
  foreignDividendsGross,
  notices,
  executionId,
}: ResultCardInput): ResultCardLoad | undefined {
  const first = stored[0];
  const last = stored[stored.length - 1];
  if (!first || !last) return undefined;
  const missing = missingFields(stored);
  if (missing.length > 0) {
    return { ok: false, message: missingFieldsMessage(missing) };
  }
  const start = (first.startingCash ?? 0) + (first.startingValue ?? 0);
  const activeDays = stored.filter(positionHeld).length;
  const card: ResultCard = {
    rows: [
      [
        { label: "Start", value: formatUsd(start) },
        { label: "End", value: formatUsd(last.portfolioValue ?? 0) },
      ],
      ...returnRows(benchmark, last, returnBasis),
      [{ label: "Data source", value: dataSourceValue(provider) }],
      ...(closeOnUniverseDrop === undefined
        ? []
        : [[{ label: CLOSE_ON_DROP_LABEL, value: closeOnDropValue(closeOnUniverseDrop) }]]),
      [
        { label: "Sharpe", value: formatRatio(last.sharpe) },
        { label: "Sortino", value: formatRatio(last.sortino) },
      ],
      [
        { label: "Max drawdown", value: formatDrawdown(last.maxDrawdown ?? 0) },
        { label: "Active days", value: `${activeDays} of ${stored.length}` },
      ],
    ],
  };
  const notes = cardNotes(returnBasis, foreignDividendsGross);
  if (notes.length > 0) card.notes = notes;
  const shownNotices = noticeLines(notices);
  if (shownNotices.length > 0) card.notices = shownNotices;
  const details = runDetailsLine(executionId);
  if (details) card.details = details;
  if (activeDays === 0) {
    // Without this a tradeless run reads as a broken one: zeros and dashes, no reason.
    card.noTrades = [
      noTradesLine(stored.length),
      "Return and drawdown stay at 0 and Sharpe and Sortino are not defined.",
    ];
  }
  return { ok: true, card };
}
