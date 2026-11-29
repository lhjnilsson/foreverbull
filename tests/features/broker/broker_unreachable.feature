Feature: Unreachable broker
  fbull says when it can't reach foreverbull.

  @smoke
  Scenario: Signing in when the broker doesn't answer says foreverbull couldn't be reached
    Given foreverbull is running
    When I sign in and the broker doesn't answer
    Then the sign-in fails because the broker is unreachable
    And nothing was saved

  # fbull backtest list dials ListBacktests and does not create a
  # backtest. It is not login. Expected failure: observed: exit 1,
  # empty stdout, and a rich traceback on stderr ending in
  # StatusCode.UNAVAILABLE, failed to connect to all addresses,
  # Connection refused. The command does not need a broker that
  # answers. It is nightly because the failure is expected.
  @xfail_unreachable_traceback
  Scenario: Listing backtests when the broker doesn't answer says foreverbull couldn't be reached
    Given foreverbull is running
    When I list backtests and the broker doesn't answer
    Then the list fails because the broker is unreachable
    And the refused command saved nothing
