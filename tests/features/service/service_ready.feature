Feature: Service readiness
  A registered service is started and becomes ready. A bad image is reported as an error.

  # Expected failure: observed: a registered service stays stuck in CREATED
  # and never reaches READY.
  @xfail
  Scenario: A registered service becomes ready
    Given foreverbull is running
    When I register a service
    Then the service status is "READY"

  # Expected failure: observed: a registered service stays stuck in CREATED
  # and never reaches ERROR. Same bug: registration stores the image and
  # nothing starts it. The sentence is the expected copy.
  @xfail
  Scenario: A service with a bad image goes to ERROR with a clear reason
    Given foreverbull is running
    When I register a service with a bad image
    Then the service status is "ERROR"
    And the service reason is "Couldn't pull the image 'bdd/not-an-image:missing', so the service didn't start. Check the image name and tag, then register the service again with the right image."
