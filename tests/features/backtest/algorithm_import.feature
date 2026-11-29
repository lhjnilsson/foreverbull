Feature: Algorithm file that can't be imported
  fbull backtest run names the line when the algorithm file can't be imported.

  # Expected failure: observed: a failing algorithm import prints a rich
  # traceback ending in ModuleNotFoundError: No module named
  # 'not_a_real_module_bdd' from exec_module instead of a sentence. The
  # file is loaded only after the broker opens a session, so this needs
  # the Kind cluster. It is nightly: an expected failure stays off the
  # smoke tier.
  @xfail_import_traceback
  Scenario: Running a backtest whose algorithm file can't be imported says which line failed
    Given foreverbull is running
    And a project made from the simple template
    And the demo backtest has been run
    When I run the demo backtest with an algorithm file whose import fails
    Then the run fails because the algorithm couldn't be loaded
    And the refused run saved nothing
