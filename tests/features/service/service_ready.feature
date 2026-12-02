Feature: Service readiness
  A registered service is started and becomes ready. A bad image is reported as an error.

  Scenario: A registered service becomes ready
    Given foreverbull is running
    When I register a service
    Then the service status is "READY"
    And the service pod has the resource limits, the service account, and an owner

  Scenario: A service with a bad image goes to ERROR with a clear reason
    Given foreverbull is running
    When I register a service with a bad image
    Then the service status is "ERROR"
    And the service reason is "Couldn't pull the image 'bdd/not-an-image:missing', so the service didn't start. Check the image name and tag, then register the service again with the right image."
    And no pod from that failed start remains
