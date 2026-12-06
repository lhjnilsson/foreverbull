// The Services register form stores this string and renders it with no rewrite.
export function apiErrorMessage(body: unknown): string {
  if (typeof body === "object" && body !== null && "error" in body) {
    const message = (body as { error: unknown }).error;
    if (typeof message === "string") return message;
  }
  return "";
}
