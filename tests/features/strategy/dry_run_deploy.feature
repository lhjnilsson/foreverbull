Feature: Dry-run paper deployment
  A paper dry-run starts without a trading profile.

  # The empty-portfolio dry-run log line is not covered: a deployment
  # waits for the next exchange close, which the suite cannot advance.
  Scenario: A dry-run paper deployment starts without a trading profile and sends no orders
    Given foreverbull is running
    And a service is registered
    And the demo backtest has been run
    And the strategy bdd-dry-run is created with `fbull strategy create`
    When I add a version of bdd-dry-run from the service image
    And the strategy has a completed experiment
    And I deploy it as a dry run on paper
    Then the Deployment table shows Strategy bdd-dry-run, Mode PAPER, Dry Run true, Status RUNNING
    And fbull strategy status bdd-dry-run exits 0 with no warning line
    And the bdd-dry-run deployment is stopped

  Scenario: Creating a strategy with `fbull strategy create` works
    Given foreverbull is running
    When I run fbull strategy create bdd-cli-create
    Then the command exits 0 and shows the Created Strategy table for bdd-cli-create

  Scenario: Deploying a strategy without --rev is refused and stores nothing
    Given foreverbull is running
    And the strategy bdd-deploy-norev is created with `fbull strategy create`
    When I deploy bdd-deploy-norev without --rev
    Then the deployment is refused because no version was chosen
    And the refused deployment stored nothing

  Scenario: Running an experiment without --rev is refused and stores nothing
    Given foreverbull is running
    And the strategy bdd-experiment-norev is created with `fbull strategy create`
    When I run an experiment of bdd-experiment-norev without --rev
    Then the experiment is refused because no version was chosen
    And the refused experiment stored nothing
