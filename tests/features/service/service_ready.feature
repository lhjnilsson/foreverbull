Feature: Service readiness
  A registered service is started and becomes ready.

  # Expected failure: registration stores the image but nothing starts it yet,
  # so the status stays CREATED. Remove @xfail when start and status exist.
  @xfail
  Scenario: A registered service becomes ready
    Given foreverbull is running
    When I register a service
    Then the service status is "READY"
