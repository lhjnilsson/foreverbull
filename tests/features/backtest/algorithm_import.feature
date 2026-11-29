Feature: Algorithm file that can't be imported
  fbull backtest run names the line when the algorithm file can't be imported.

  @smoke
  Scenario: Running a backtest whose algorithm file can't be imported says which line failed
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I run the demo backtest with an algorithm file whose import fails
    Then the run fails because the algorithm couldn't be loaded
    And the refused run saved nothing
