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
