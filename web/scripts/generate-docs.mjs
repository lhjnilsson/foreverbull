import { mkdir, readdir, readFile, stat, writeFile } from "node:fs/promises";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { docsCatalog, repository } from "./catalog.mjs";
import { parseMarkdown } from "../src/markdown-parse.ts";
import { blobRoot, briefText, mapLinks, maxMarkdownBytes, plainText, policyHref } from "../src/markdown.ts";

export class DocsGenerationError extends Error {
  constructor(problems) {
    super(`docs generation failed:\n${problems.join("\n")}`);
    this.name = "DocsGenerationError";
    this.problems = problems;
  }
}

function sectionId(title) {
  return title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "");
}

function insideRoot(root, candidate) {
  const resolvedRoot = path.resolve(root);
  const resolved = path.resolve(candidate);
  return resolved === resolvedRoot || resolved.startsWith(`${resolvedRoot}${path.sep}`);
}

function firstParagraph(blocks) {
  for (const block of blocks) {
    if (block.type === "paragraph") return plainText(block.children);
  }
  return "";
}

async function readSource(root, rel) {
  if (rel.includes("..") || path.isAbsolute(rel)) return { problem: `invalid path ${rel}` };
  const abs = path.resolve(root, rel);
  if (!insideRoot(root, abs)) return { problem: `invalid path ${rel}` };
  let info;
  try {
    info = await stat(abs);
  } catch {
    return { problem: `missing ${rel}` };
  }
  if (!info.isFile()) return { problem: `missing ${rel}` };
  if (info.size > maxMarkdownBytes) return { problem: `too large ${rel}` };
  const text = await readFile(abs, "utf8");
  if (text.length > maxMarkdownBytes) return { problem: `too large ${rel}` };
  return { text };
}

export async function generateDocs({ root, catalog = docsCatalog, discoverUncurated = true, outFile }) {
  const problems = [];
  const slugs = new Set();
  for (const entry of catalog) {
    if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(entry.slug)) problems.push(`invalid slug ${entry.slug}`);
    if (slugs.has(entry.slug)) problems.push(`duplicate slug ${entry.slug}`);
    slugs.add(entry.slug);
    if (typeof entry.path !== "string" || entry.path === "") problems.push(`invalid path ${entry.path}`);
  }
  if (discoverUncurated) {
    const docsDir = path.resolve(root, "docs");
    let names = [];
    try {
      const info = await stat(docsDir);
      if (info.isDirectory()) names = await readdir(docsDir);
    } catch {
      names = [];
    }
    const curated = new Set(catalog.map((entry) => entry.path));
    for (const name of names) {
      if (!name.endsWith(".md")) continue;
      const rel = `docs/${name}`;
      if (!curated.has(rel)) problems.push(`uncurated ${rel}`);
    }
  }
  const docsByPath = new Map(catalog.map((entry) => [entry.path, entry.slug]));
  const loaded = [];
  for (const entry of catalog) {
    const source = await readSource(root, entry.path);
    if (source.problem) {
      problems.push(source.problem);
      continue;
    }
    let parsed;
    try {
      parsed = parseMarkdown(source.text);
    } catch (err) {
      const detail = err instanceof Error ? err.message : "parse failed";
      problems.push(`${entry.path}: ${detail}`);
      continue;
    }
    const title = parsed.headings.find((heading) => heading.level === 1)?.text ?? "";
    if (title.trim() === "") problems.push(`missing title in ${entry.path}`);
    loaded.push({ entry, parsed, title });
  }
  if (problems.length > 0) throw new DocsGenerationError(problems);

  const sections = [];
  const seenSections = new Set();
  for (const entry of catalog) {
    const id = sectionId(entry.section);
    if (seenSections.has(id)) continue;
    seenSections.add(id);
    sections.push({ id, title: entry.section });
  }
  const docs = loaded.map(({ entry, parsed, title }) => {
    const blocks = mapLinks(parsed.blocks, (href) => policyHref(href, entry.path, docsByPath));
    return {
      slug: entry.slug,
      title,
      section: sectionId(entry.section),
      summary: briefText(firstParagraph(parsed.blocks)),
      sourcePath: entry.path,
      sourceUrl: `${blobRoot}${entry.path}`,
      headings: parsed.headings,
      blocks,
    };
  });
  const manifest = { repository, sections, docs };
  if (outFile) {
    await mkdir(path.dirname(outFile), { recursive: true });
    await writeFile(outFile, `${JSON.stringify(manifest, null, 2)}\n`);
  }
  return manifest;
}

async function main() {
  const root = process.env.FOREVERBULL_DOCS_ROOT
    ? path.resolve(process.env.FOREVERBULL_DOCS_ROOT)
    : path.resolve(import.meta.dirname, "../..");
  const outFile = path.resolve(import.meta.dirname, "../src/generated/docs.json");
  try {
    await generateDocs({ root, outFile });
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    console.error(message);
    process.exitCode = 1;
  }
}

const entry = process.argv[1] ? pathToFileURL(path.resolve(process.argv[1])).href : "";
if (entry === import.meta.url) await main();
