Feature: Broker HTTP API
  A running foreverbull answers requests on its HTTP API.

  @smoke
  Scenario: The broker reports that it is healthy
    Given foreverbull is running
    When I ask the broker for its health
    Then the broker says it is healthy
