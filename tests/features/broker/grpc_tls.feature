Feature: Remote gRPC
  A client reaches the broker through Traefik with TLS.

  @smoke
  Scenario: Remote gRPC over TLS through Traefik works
    Given foreverbull is running
    When I dial the broker over gRPC with TLS through Traefik
    Then the broker answers
