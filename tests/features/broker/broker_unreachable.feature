Feature: Unreachable broker
  fbull says when it can't reach foreverbull.

  @smoke
  Scenario: Signing in when the broker doesn't answer says foreverbull couldn't be reached
    Given foreverbull is running
    When I sign in and the broker doesn't answer
    Then the sign-in fails because the broker is unreachable
    And nothing was saved

  @smoke
  Scenario: Listing backtests when the broker doesn't answer says foreverbull couldn't be reached
    Given foreverbull is running
    When I list backtests and the broker doesn't answer
    Then the list fails because the broker is unreachable
    And the refused command saved nothing
