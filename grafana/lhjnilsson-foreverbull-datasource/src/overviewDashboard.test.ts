import fs from 'fs';
import path from 'path';

interface DashboardLink {
  url?: string;
  title?: string;
  tooltip?: string;
}

interface DashboardTarget {
  queryType?: string;
  backtest?: string;
  execution?: { id?: string };
  metrics?: Array<{ name?: string }>;
}

interface OverrideProperty {
  id?: string;
  value?: unknown;
}

interface FieldOverride {
  matcher?: { id?: string; options?: string };
  properties?: OverrideProperty[];
}

interface DashboardPanel {
  title?: string;
  type?: string;
  description?: string;
  targets?: DashboardTarget[];
  fieldConfig?: {
    defaults?: { noValue?: string; decimals?: number; unit?: string };
    overrides?: FieldOverride[];
  };
  options?: { reduceOptions?: { calcs?: string[] }; legend?: { calcs?: string[] } };
  transformations?: Array<{ id?: string; options?: { reducers?: string[] } }>;
}

interface DashboardFile {
  uid?: string;
  title?: string;
  time?: { from?: string; to?: string };
  links?: DashboardLink[];
  panels?: DashboardPanel[];
  templating?: { list?: Array<{ name?: string; allValue?: string; includeAll?: boolean }> };
}

function readDashboard(name: string): { raw: string; json: DashboardFile } {
  const file = path.join(__dirname, '..', 'provisioning', 'dashboards', name);
  const raw = fs.readFileSync(file, 'utf8');
  return { raw, json: JSON.parse(raw) as DashboardFile };
}

describe('backtest overview dashboard', () => {
  const overview = readDashboard('backtest-overview.json');
  const execution = readDashboard('executions.json');
  const compare = readDashboard('strategy-compare.json');

  it('is a separate board with a two-year window', () => {
    expect(overview.json.uid).toBe('fb-backtest-overview');
    expect(overview.json.title).toBe('Backtest overview');
    expect(overview.json.time).toEqual({ from: 'now-2y', to: 'now' });
    expect(overview.raw).not.toContain('now-30y');
    expect(overview.raw).not.toContain('executionId');
    expect(overview.json.uid).not.toBe(execution.json.uid);
    expect(overview.json.uid).not.toBe(compare.json.uid);
    expect(execution.json.uid).toBe('ee9ep4jxtwkcgf');
    expect(compare.json.uid).toBe('fb-strategy-compare');
  });

  it('lists overlapping runs with ListExecutionOverview and links each row back', () => {
    expect(overview.raw).toContain('ListExecutionOverview');
    expect(overview.raw).toContain('/d/ee9ep4jxtwkcgf?var-execution=${__data.fields.execution}');
    expect(overview.raw).toContain('var-backtest=${__data.fields.backtest}');
    expect(overview.raw).toContain('percentunit');
    expect(overview.raw).toContain('currencyUSD');
    expect(overview.raw).toContain('starting_portfolio_value');
    expect(overview.raw).toContain('"value": "Start"');
    expect(overview.raw).toContain('"value": "End"');
    expect(overview.raw).toContain('"value": "Start value"');
    expect(overview.raw).toContain('"value": "End value"');
    expect(overview.raw).toContain('"value": "Total return"');
    expect(overview.raw).toContain('"value": "Benchmark"');
    expect(overview.raw).toContain('"value": "Sharpe"');
    expect(overview.raw).toContain('"value": "Sortino"');
    expect(overview.raw).toContain('"value": "Max drawdown"');
    expect(overview.raw).toContain('active_days');
    expect(overview.raw).toContain('"value": "Active days"');
    expect(overview.raw).toContain('"value": "No trades"');
    expect(overview.raw).not.toContain('Starting portfolio value');
    expect(overview.raw).not.toContain('Ending portfolio value');
    expect(overview.raw).not.toContain('Start date');
    expect(overview.raw).not.toContain('End date');
    expect(overview.raw).not.toContain('Algorithm period return');
    const targets = (overview.json.panels ?? []).flatMap((panel) => panel.targets ?? []);
    expect(targets.length).toBeGreaterThan(0);
    for (const target of targets) {
      expect(target.queryType).toBe('ListExecutionOverview');
      expect(target.backtest).toBe('$backtest');
      expect(target.execution).toBeUndefined();
    }
    const backtest = (overview.json.templating?.list ?? []).find((variable) => variable.name === 'backtest');
    expect(backtest?.includeAll).toBe(true);
    expect(backtest?.allValue).toBe('*');
  });

  it('keeps the execution page link to this board', () => {
    const link = (execution.json.links ?? []).find((item) => item.url === '/d/fb-backtest-overview');
    expect(link?.title).toBe('Backtest overview');
    expect(execution.raw).toContain('ee9ep4jxtwkcgf');
  });

  it('links each board back to foreverbull when the web origin is set', () => {
    const executionLink = (execution.json.links ?? []).find((item) => item.title === 'Open in foreverbull');
    const overviewLink = (overview.json.links ?? []).find((item) => item.title === 'Open in foreverbull');
    expect(executionLink?.url).toBe('__FOREVERBULL_WEB_URL__${web_path}');
    expect(executionLink?.tooltip).toBe('Open this backtest in foreverbull to run it again or share it.');
    expect(overviewLink?.url).toBe('__FOREVERBULL_WEB_URL__/backtests');
    expect(overviewLink?.tooltip).toBe('Create a backtest or start a run in foreverbull.');
    expect(execution.raw).not.toContain('/backtests/');
    expect(execution.raw).not.toContain('Open the run');
    expect(compare.raw).not.toContain('Open in foreverbull');
  });

  it('shows total and price return side by side on the run page, the benchmark too', () => {
    const metrics = (title: string) =>
      (execution.json.panels ?? [])
        .find((panel) => panel.title === title)
        ?.targets?.flatMap((target) => (target.metrics ?? []).map((metric) => metric.name));
    expect(metrics('Total return · Price return')).toEqual(['total_return', 'price_return']);
    expect(metrics('Daily returns')).toEqual(['returns', 'price_returns']);
    expect(metrics('Benchmark total return · price return')).toEqual(['benchmark', 'benchmark_price_return']);
    expect(execution.raw).toContain('dividends paid on the ex-date');
    expect(execution.raw).toContain('adjusted-close return (dividends inside prices)');
  });

  it('shows the No trades column and dashes an unset ratio', () => {
    const table = (overview.json.panels ?? []).find((panel) => panel.type === 'table');
    const override = (name: string) => table?.fieldConfig?.overrides?.find((item) => item.matcher?.options === name);
    const property = (name: string, id: string) => override(name)?.properties?.find((item) => item.id === id)?.value;

    expect(property('no_trades', 'displayName')).toBe('No trades');
    expect(property('no_trades', 'custom.wrapText')).toBe(true);
    expect(property('sharpe', 'noValue')).toBe('-');
    expect(property('sortino', 'noValue')).toBe('-');
    expect(property('max_drawdown', 'noValue')).toBeUndefined();
    expect(property('price_return', 'noValue')).toBeUndefined();
    expect(property('algorithm_period_return', 'noValue')).toBeUndefined();

    expect(table?.description).toBe(
      "One row per backtest run in the selected time range. Sharpe and Sortino show - when the run didn't produce them. When a run held no position, the No trades column says so. Select a row to open that run."
    );

    const best = (overview.json.panels ?? []).find((panel) => panel.title === 'Best Sharpe');
    expect(best?.fieldConfig?.defaults?.noValue).toBe('-');
    expect(overview.raw).not.toContain('A missing ratio stays empty');
    expect(overview.raw).not.toContain('a missing ratio stays empty');
  });

  it('shows overview percents to one decimal and leaves ratios at two', () => {
    const table = (overview.json.panels ?? []).find((panel) => panel.type === 'table');
    const property = (name: string, id: string) => {
      const override = table?.fieldConfig?.overrides?.find((item) => item.matcher?.options === name);
      return override?.properties?.find((item) => item.id === id)?.value;
    };
    for (const name of ['algorithm_period_return', 'price_return', 'max_drawdown']) {
      expect(property(name, 'unit')).toBe('percentunit');
      expect(property(name, 'decimals')).toBe(1);
    }
    const worst = (overview.json.panels ?? []).find((panel) => panel.title === 'Worst drawdown');
    expect(worst?.fieldConfig?.defaults?.unit).toBe('percentunit');
    expect(worst?.fieldConfig?.defaults?.decimals).toBe(1);
    expect(property('sharpe', 'decimals')).toBe(2);
    expect(property('sortino', 'decimals')).toBe(2);
    expect(property('portfolio_value', 'decimals')).toBe(2);
    expect(property('starting_portfolio_value', 'decimals')).toBe(2);
  });

  it('reduces end-of-run panels with last and leaves session series on lastNotNull', () => {
    const named = (panels: DashboardPanel[] | undefined, type: string, title: string) =>
      (panels ?? []).find((panel) => panel.type === type && panel.title === title);

    for (const title of ['Portfolio value', 'Total return · Price return', 'Max drawdown', 'Sharpe']) {
      const panel = named(execution.json.panels, 'stat', title);
      expect(panel?.options?.reduceOptions?.calcs).toEqual(['last']);
      expect(panel?.fieldConfig?.defaults?.noValue).toBe('-');
      expect(JSON.stringify(panel)).not.toContain('lastNotNull');
    }

    for (const title of [
      'Portfolio value',
      'Drawdown',
      'Benchmark total return · price return',
      'Alpha',
      'Sharpe',
      'Sortino',
      'Beta',
    ]) {
      const panel = named(execution.json.panels, 'timeseries', title);
      expect(panel?.options?.legend?.calcs).toEqual(['last']);
      expect(panel?.fieldConfig?.defaults?.noValue).toBe('-');
      expect(JSON.stringify(panel)).not.toContain('lastNotNull');
    }

    for (const title of [
      'Daily returns',
      'Cash',
      'PnL',
      'Capital used',
      'Long / short value',
      'Exposure',
      'Leverage',
    ]) {
      const panel = (execution.json.panels ?? []).find((item) => item.title === title);
      expect(panel?.options?.legend?.calcs).toEqual(['lastNotNull']);
      expect(panel?.fieldConfig?.defaults?.noValue).toBeUndefined();
    }

    for (const title of ['Portfolio value', 'Drawdown', 'Sharpe']) {
      const panel = named(compare.json.panels, 'timeseries', title);
      expect(panel?.options?.legend?.calcs).toEqual(['last']);
      expect(panel?.fieldConfig?.defaults?.noValue).toBe('-');
      expect(JSON.stringify(panel)).not.toContain('lastNotNull');
    }

    const table = (compare.json.panels ?? []).find((panel) => panel.type === 'table');
    expect(table?.transformations?.find((item) => item.id === 'reduce')?.options?.reducers).toEqual(['last']);
    expect(table?.fieldConfig?.defaults?.noValue).toBe('-');
    expect(JSON.stringify(table)).not.toContain('lastNotNull');

    expect(named(overview.json.panels, 'stat', 'Best Sharpe')?.options?.reduceOptions?.calcs).toEqual(['max']);
    expect(named(overview.json.panels, 'stat', 'Worst drawdown')?.options?.reduceOptions?.calcs).toEqual(['min']);
  });
});
