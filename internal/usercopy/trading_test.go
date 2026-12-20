package usercopy

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTradingProviderSentences(t *testing.T) {
	t.Parallel()
	require.Equal(t,
		"This backtest has no price provider, so trading can't load prices. Create the backtest again with --provider yahoo, stooq, or alpaca, then run `fbull trading run` again.",
		TradingProviderMissing(""))
	require.Equal(t,
		"This backtest has no price provider, so trading can't load prices. Run `fbull backtest delete spy` first. Create the backtest again with --provider yahoo, stooq, or alpaca, then run `fbull trading run` again.",
		TradingProviderMissing("spy"))
	require.Equal(t,
		"Trading can't use price provider 'binance'. It must be yahoo, stooq, or alpaca. Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
		TradingProviderUnknown("binance", ""))
	require.Equal(t,
		"Trading can't use price provider 'binance'. It must be yahoo, stooq, or alpaca. Run `fbull backtest delete spy` first. Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
		TradingProviderUnknown("binance", "spy"))
	require.Equal(t,
		"Trading can't use that price provider. It must be yahoo, stooq, or alpaca. Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
		TradingProviderUnknown("yahoo\nDROP", ""))
	require.Equal(t,
		"Trading can't use that price provider. It must be yahoo, stooq, or alpaca. Run `fbull backtest delete spy` first. Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
		TradingProviderUnknown("yahoo\nDROP", "spy"))
	require.Equal(t,
		"Trading can't use that price provider. It must be yahoo, stooq, or alpaca. Create the backtest again with --provider set to one of those, then run `fbull trading run` again.",
		TradingProviderUnknown("alpaca\x7f", ""))
}

func TestCalendarSentences(t *testing.T) {
	t.Parallel()
	require.Equal(t,
		"trading: foreverbull has no XNYS trading sessions stored, so it won't trade. Restart foreverbull with `fbenv stop && fbenv start`, then run `fbull trading run` again.",
		XNYSCalendarNotStored())
	require.Equal(t,
		"foreverbull has no XNYS trading calendar stored, so it can't schedule a session. Restart foreverbull with `fbenv stop && fbenv start`.",
		ScheduleCalendarNotStored("XNYS"))
	require.Equal(t,
		"foreverbull has no XLON trading calendar. It loads XNYS sessions when it starts.",
		ScheduleCalendarNotStored("XLON"))
	require.Equal(t,
		"foreverbull has no trading calendar for that exchange. It loads XNYS sessions when it starts.",
		ScheduleCalendarNotStored("xnys"))
	require.Equal(t,
		"foreverbull has no trading calendar stored for XNYS.",
		CalendarNotStored("XNYS"))
	require.Equal(t,
		"foreverbull has no trading calendar stored for that exchange.",
		CalendarNotStored("not a code"))
	require.Equal(t,
		"1989-12-31 is before the XNYS calendar's first session 1990-01-02.",
		CalendarOutside("XNYS", "1989-12-31", "1990-01-02", "1990-01-02", "2035-12-31"))
	require.Equal(t,
		"The XNYS calendar ends on 2035-12-31.",
		CalendarOutside("XNYS", "2035-12-31", "2036-01-02", "1990-01-02", "2035-12-31"))
	require.Equal(t,
		"1989-12-31 is before the XNYS calendar's first session 1990-01-02, and the XNYS calendar ends on 2035-12-31.",
		CalendarOutside("XNYS", "1989-12-31", "2036-01-02", "1990-01-02", "2035-12-31"))
	require.Equal(t,
		"The XNYS calendar has no session on 2024-03-29.",
		CalendarOutside("XNYS", "2024-03-29", "2024-03-29", "1990-01-02", "2035-12-31"))
	require.Equal(t,
		"The XNYS calendar doesn't include every date from 2024-03-29 through 2024-03-31.",
		CalendarOutside("XNYS", "2024-03-29", "2024-03-31", "1990-01-02", "2035-12-31"))
	require.Equal(t,
		"foreverbull's trading calendar doesn't cover that date.",
		CalendarOutside("XNYS", "March", "2024-03-31", "1990-01-02", "2035-12-31"))
}

func TestStooqExchangeSentences(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Stooq needs an exchange, but STOOQ_EXCHANGE isn't set on the broker. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again. With US, foreverbull asks Stooq for symbols such as aapl.us.", StooqExchangeMissing)
	require.Equal(t,
		"Stooq doesn't support exchange 'L' yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("L"))
	require.Equal(t,
		"Stooq doesn't support exchange 'DE' yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("DE"))
	require.Equal(t,
		"Stooq doesn't support exchange 'UK' yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("UK"))
	require.Equal(t,
		"Stooq doesn't support exchange 'TO' yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("TO"))
	require.Equal(t,
		"Stooq doesn't support that exchange yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("x\x1b[2J"))
	require.Equal(t,
		"Stooq doesn't support that exchange yet. Only US is supported. Set the Helm value broker.stooqExchange to US and upgrade the release, then run `fbull backtest create` or `fbull trading run` again.",
		StooqExchangeUnsupported("US\x7f"))
}
