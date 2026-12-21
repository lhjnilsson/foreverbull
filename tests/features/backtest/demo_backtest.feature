Feature: Demo backtest
  A project made from the simple template backtests over the demo dates, trades, and reports its return.

  @smoke
  Scenario: The demo backtest trades and reports its return
    Given foreverbull is running
    And a project made from the simple template
    When I create and run the demo backtest
    Then the backtest makes trades and reports its return
    And the backtest summary shows the recorded demo results

  @smoke
  Scenario: The demo run's cash and value add up every session
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run's cash and value add up every session

  @smoke
  Scenario: The demo run's total and price returns follow from its value and dividends
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run's total and price returns follow from its value and dividends

  @smoke
  Scenario: The demo run's metrics match a recomputation from its daily returns
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run's metrics match a recomputation from its daily returns

  @smoke
  Scenario: The demo run has one period per NYSE session
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run has one period per NYSE session

  @smoke
  Scenario: The demo run's stored fills carry instrument ids and the ticker on that day
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run's stored fills carry instrument ids and the ticker on that day

  @smoke
  Scenario: The demo run's fills come on the next session at the close with slippage
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I read the demo run's periods, fills and bars
    Then the demo run's fills come on the next session at the close with slippage

  # After the correctness smokes and before the stale-bundle scenario.
  # The two executions are the session's first demo run and the run below.
  Scenario: Two runs of the demo backtest are identical
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I run the demo backtest again
    Then the two demo runs have identical periods and transactions

  @smoke
  Scenario: A stale bundle rebuilds exactly once
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When the stored bundle is marked stale
    And I run the demo backtest again
    Then the bundle is rebuilt once
    When I run the demo backtest again
    Then the bundle is not rebuilt

  @smoke
  Scenario: The broker keeps working through a Zipline restart
    Given foreverbull is running
    And a project made from the simple template
    When Zipline restarts
    And I create and run a backtest named demo-restart
    Then the demo-restart backtest finishes
    And the broker pods haven't restarted
