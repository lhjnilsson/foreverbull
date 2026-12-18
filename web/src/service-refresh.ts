export const refreshButtonLabel = "Check this image again.";

export const refreshNote =
  "Rebuild the image with the same tag first. Strategy versions already saved keep the algorithm they were checked with. A new version uses the algorithm this check stores.";

export function showRefresh(status: string | undefined, allowCreate: boolean): boolean {
  return allowCreate && status === "READY";
}

export function refreshTarget(image: string): { url: string; body: { image: string } } {
  return { url: "/api/services/refresh", body: { image } };
}
