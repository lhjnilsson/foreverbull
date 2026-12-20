export const refreshButtonLabel = "Check this image again.";

export const refreshNote =
  "Rebuild the image with the same tag first. Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. A new version uses the algorithm and the digest this check stores.";

export function showRefresh(status: string | undefined, allowCreate: boolean): boolean {
  return allowCreate && status === "READY";
}

export function refreshTarget(image: string): { url: string; body: { image: string } } {
  return { url: "/api/services/refresh", body: { image } };
}
