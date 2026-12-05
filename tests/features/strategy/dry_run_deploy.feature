Feature: Dry-run paper deployment
  A paper dry-run starts without a trading profile.

  # The empty-portfolio dry-run log line is not covered: a deployment
  # waits for the next exchange close, which the suite cannot advance.
  # Nightly run 47576940603: fbull strategy version add bdd-dry-run
  # exited 1. gRPC UNIMPLEMENTED, method CreateVersion not implemented.
  # bdd-dry-run is created through POST /api/strategies because
  # `fbull strategy create` is unimplemented; see the scenario below.
  @xfail_strategy_version_add_unimplemented
  Scenario: A dry-run paper deployment starts without a trading profile and sends no orders
    Given foreverbull is running
    And a service is registered
    And the demo backtest has been run
    And the strategy bdd-dry-run is created
    When I add a version of bdd-dry-run from the service image
    And the strategy has a completed experiment
    And I deploy it as a dry run on paper
    Then the Deployment table shows Strategy bdd-dry-run, Mode PAPER, Dry Run true, Status RUNNING
    And fbull strategy status bdd-dry-run exits 0 with no warning line
    And the bdd-dry-run deployment is stopped

  # Nightly run 47572468366: fbull strategy create exited 1.
  # gRPC UNIMPLEMENTED, method CreateStrategy not implemented.
  @xfail_strategy_create_unimplemented
  Scenario: Creating a strategy with `fbull strategy create` works
    Given foreverbull is running
    When I run fbull strategy create bdd-cli-create
    Then the command exits 0 and shows the Created Strategy table for bdd-cli-create
