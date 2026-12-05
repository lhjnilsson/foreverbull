import { createElement, type ReactNode } from "react";

const DETAILS_LABEL = "Details:";

function detailsLine(details: string): ReactNode {
  if (!details.startsWith(`${DETAILS_LABEL} `)) return createElement("p", { key: "details" }, details);
  return createElement(
    "p",
    { key: "details" },
    `${DETAILS_LABEL} `,
    createElement("code", null, details.slice(DETAILS_LABEL.length + 1)),
  );
}

export function NoticeBlock({ lines, details }: { lines?: string[]; details?: string }) {
  if ((!lines || lines.length === 0) && !details) return null;
  const children: ReactNode[] = (lines ?? []).map((line, index) =>
    createElement("p", { key: `${index}:${line}` }, line),
  );
  if (details) children.push(detailsLine(details));
  return createElement("div", { className: "text-muted-foreground" }, ...children);
}
