Feature: Buy-and-hold dividends
  A buy-and-hold backtest over the demo dates books dividend cash on the ex-date.

  Scenario: Dividends are credited on the ex-date
    Given foreverbull is running
    And a buy-and-hold project over the demo dates
    When I create and run the hold backtest
    Then the stored AAPL and MSFT dividends match the cited Q1 2021 values
    And dividends are credited on each ex-date from the shares held at the previous close
    And the hold run's cash identities include the dividend cash
    And the hold run's total return exceeds its price return by the dividend cash
    And the backtest summary shows the ex-date dividend note
