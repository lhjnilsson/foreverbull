Feature: Grafana links
  The provisioned dashboards point at the foreverbull web page.

  @smoke
  Scenario: The Grafana dashboards link to the foreverbull web page
    Given foreverbull is running
    When I read the provisioned overview and execution dashboards
    Then they link to the foreverbull web page
    And no link placeholder is left
