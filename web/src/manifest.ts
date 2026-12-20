import { blobRoot, repository, type Block, type Heading } from "./markdown.ts";

export type DocsSection = { id: string; title: string };

export type DocsEntry = {
  slug: string;
  title: string;
  section: string;
  summary: string;
  sourcePath: string;
  sourceUrl: string;
  headings: Heading[];
  blocks: Block[];
};

export type DocsManifest = {
  repository: string;
  sections: DocsSection[];
  docs: DocsEntry[];
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

export function parseManifest(value: unknown): DocsManifest | null {
  if (!isRecord(value)) return null;
  if (value.repository !== repository) return null;
  if (!Array.isArray(value.sections) || !Array.isArray(value.docs)) return null;
  const sectionIds = new Set<string>();
  for (const section of value.sections) {
    if (!isRecord(section)) return null;
    if (typeof section.id !== "string" || typeof section.title !== "string") return null;
    if (!/^[a-z0-9-]+$/.test(section.id)) return null;
    sectionIds.add(section.id);
  }
  for (const doc of value.docs) {
    if (!isRecord(doc)) return null;
    if (typeof doc.slug !== "string" || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(doc.slug)) return null;
    if (typeof doc.title !== "string" || doc.title.trim() === "") return null;
    if (typeof doc.section !== "string" || !sectionIds.has(doc.section)) return null;
    if (typeof doc.summary !== "string") return null;
    if (typeof doc.sourcePath !== "string" || doc.sourcePath.includes("..") || doc.sourcePath.startsWith("/")) {
      return null;
    }
    if (doc.sourceUrl !== `${blobRoot}${doc.sourcePath}`) return null;
    if (!Array.isArray(doc.headings) || !Array.isArray(doc.blocks)) return null;
  }
  return value as DocsManifest;
}
