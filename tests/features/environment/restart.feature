Feature: Restarting the environment
  Stopping the workloads and starting them again leaves the demo backtest and its result.

  # Collected last. Stopping scales every workload to zero, so an earlier
  # place in the run would cut off the scenarios that follow.
  Scenario: Stopping and starting foreverbull keeps the demo backtest and its result
    Given foreverbull is running
    And the demo backtest has been run
    When I save the demo backtest list, execution and HTTP body
    And I stop foreverbull
    And I start foreverbull
    Then the demo backtest list row is unchanged
    And the saved execution output is unchanged
    And the saved execution HTTP body is unchanged
