import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { test } from "node:test";
import { docsCatalog } from "../scripts/catalog.mjs";
import { DocsGenerationError, generateDocs } from "../scripts/generate-docs.mjs";
import { docsCopy } from "./docs-copy.ts";
import { collectLinks, safeHref } from "./markdown.ts";
import { parseManifest } from "./manifest.ts";

const repoRoot = path.resolve(import.meta.dirname, "../..");

function linkText(doc: { blocks: Parameters<typeof collectLinks>[0] }, text: string): string[] {
  return collectLinks(doc.blocks)
    .filter((link) => link.text === text)
    .map((link) => link.href);
}

test("the web build generates docs before vite", () => {
  const pkg = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as {
    scripts: { prebuild: string };
  };
  assert.equal(pkg.scripts.prebuild, "node scripts/generate-docs.mjs");
});

test("generation reads titles, slugs, and rewrites doc and repo links", async () => {
  const root = await mkdtemp(path.join(tmpdir(), "fb-docs-"));
  const outFile = path.join(root, "out", "docs.json");
  try {
    await mkdir(path.join(root, "docs"), { recursive: true });
    await mkdir(path.join(root, "examples"), { recursive: true });
    await writeFile(
      path.join(root, "README.md"),
      "# Hello\n\nA short guide for the fixture.\n\nSee [there](docs/there.md#part) and [the file](examples/demo.yaml).\n",
    );
    await writeFile(path.join(root, "docs", "there.md"), "# There\n\n## Part\n\nBody of the other page.\n");
    await writeFile(path.join(root, "examples", "demo.yaml"), "name: demo\n");
    const catalog = [
      { path: "README.md", slug: "readme", section: "Guides" },
      { path: "docs/there.md", slug: "there", section: "Guides" },
    ];
    const manifest = await generateDocs({ root, catalog, outFile });
    assert.equal(manifest.docs[0].title, "Hello");
    assert.equal(manifest.docs[0].slug, "readme");
    assert.equal(manifest.docs[0].sourcePath, "README.md");
    assert.equal(manifest.docs[0].section, "guides");
    assert.match(manifest.docs[0].summary, /short guide/);
    assert.deepEqual(linkText(manifest.docs[0], "there"), ["/docs/there#part"]);
    assert.deepEqual(linkText(manifest.docs[0], "the file"), [
      "https://github.com/lhjnilsson/foreverbull/blob/main/examples/demo.yaml",
    ]);
    assert.equal(manifest.docs[1].headings.some((heading: { id: string }) => heading.id === "part"), true);
    const written = JSON.parse(readFileSync(outFile, "utf8")) as unknown;
    assert.equal(parseManifest(written)?.docs[0].slug, "readme");
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("a missing or uncurated source fails and names every cause", async () => {
  const root = await mkdtemp(path.join(tmpdir(), "fb-docs-miss-"));
  const outFile = path.join(root, "docs.json");
  try {
    await mkdir(path.join(root, "docs"), { recursive: true });
    await writeFile(path.join(root, "docs", "extra.md"), "# Extra\n\nNot in the catalog.\n");
    const catalog = [
      { path: "README.md", slug: "readme", section: "Guides" },
      { path: "docs/gone.md", slug: "gone", section: "Guides" },
    ];
    await assert.rejects(
      () => generateDocs({ root, catalog, outFile }),
      (err: unknown) => {
        assert.ok(err instanceof DocsGenerationError);
        assert.match(err.message, /missing README.md/);
        assert.match(err.message, /missing docs\/gone.md/);
        assert.match(err.message, /uncurated docs\/extra.md/);
        return true;
      },
    );
    assert.throws(() => readFileSync(outFile, "utf8"));
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("repository docs resolve internal links and leave other files on GitHub", async () => {
  const manifest = await generateDocs({ root: repoRoot, catalog: docsCatalog });
  assert.deepEqual(
    manifest.sections.map((section: { title: string }) => section.title),
    ["Guides", "Client", "Install", "Contracts", "Security"],
  );
  assert.deepEqual(
    manifest.docs.map((doc: { sourcePath: string }) => doc.sourcePath),
    docsCatalog.map((entry: { path: string }) => entry.path),
  );
  const readme = manifest.docs.find((doc: { slug: string }) => doc.slug === "readme");
  const guide = manifest.docs.find((doc: { slug: string }) => doc.slug === "strategy-run-results");
  assert.equal(readme.title, "Foreverbull");
  assert.deepEqual(linkText(guide, "Your first backtest"), ["/docs/readme#your-first-backtest"]);
  const demo = collectLinks(guide.blocks).find((link) => link.href.endsWith("/examples/demo.yaml"));
  assert.equal(demo?.href, "https://github.com/lhjnilsson/foreverbull/blob/main/examples/demo.yaml");
  const agents = collectLinks(readme.blocks).find((link) => link.href.endsWith("/AGENTS.md"));
  assert.equal(agents?.href, "https://github.com/lhjnilsson/foreverbull/blob/main/AGENTS.md");
  const analysis = collectLinks(guide.blocks).find((link) => link.href.includes("grafana/ANALYSIS.md"));
  assert.equal(analysis?.href, "https://github.com/lhjnilsson/foreverbull/blob/main/grafana/ANALYSIS.md");
  assert.equal(collectLinks(guide.blocks).some((link) => link.href === "/docs/cli"), true);
  for (const doc of manifest.docs) {
    for (const link of collectLinks(doc.blocks)) {
      if (link.href === "") continue;
      assert.equal(safeHref(link.href), link.href, `${doc.sourcePath} ${link.href}`);
      if (!link.href.startsWith("/docs/")) continue;
      const [pathPart, hash] = link.href.split("#");
      const slug = pathPart.slice("/docs/".length);
      const target = manifest.docs.find((item: { slug: string }) => item.slug === slug);
      assert.ok(target, `${doc.sourcePath} -> ${link.href}`);
      if (hash) {
        assert.equal(
          target.headings.some((heading: { id: string }) => heading.id === hash),
          true,
          `${doc.sourcePath} -> ${link.href}`,
        );
      }
    }
  }
  assert.equal(parseManifest(manifest), manifest);
  for (const entry of docsCatalog as { path: string }[]) {
    const source = readFileSync(path.join(repoRoot, entry.path), "utf8").replace(/```[\s\S]*?```/g, "");
    const atx = source.split("\n").filter((line) => /^#{1,6} \S/.test(line)).length;
    const doc = manifest.docs.find((item: { sourcePath: string }) => item.sourcePath === entry.path);
    assert.equal(doc.headings.length, atx, entry.path);
  }
});

test("the broker image copies every catalog source", () => {
  const dockerfile = readFileSync(path.join(repoRoot, "docker/Dockerfile"), "utf8");
  const ignore = readFileSync(path.join(repoRoot, ".dockerignore"), "utf8");
  assert.match(dockerfile, /FOREVERBULL_DOCS_ROOT=\/docs-src/);
  for (const entry of docsCatalog as { path: string }[]) {
    if (entry.path.startsWith("docs/")) {
      assert.match(dockerfile, /COPY docs\/ \/docs-src\/docs\//);
    } else {
      assert.ok(dockerfile.includes(entry.path), entry.path);
    }
    assert.equal(ignore.includes("**/*"), true);
  }
});

test("docs page copy stays on the curated labels", () => {
  assert.deepEqual(docsCopy, {
    title: "Docs",
    intro: "Guides and references from this repository.",
    onThisPage: "On this page",
    viewSource: "View source",
    repository: "Repository",
    notFound: "This page isn't in the docs.",
    allDocs: "All docs",
    empty: "No docs are published.",
    unavailable: "Couldn't load the docs. Refresh the page.",
    newTab: " (opens in a new tab)",
  });
  const page = readFileSync(new URL("./routes/docs.tsx", import.meta.url), "utf8");
  for (const key of Object.keys(docsCopy)) {
    assert.match(page, new RegExp(`docsCopy\\.${key}`));
  }
  assert.match(page, /<Link to=\{docsPath\}>/);
  assert.match(page, /<nav aria-label="Docs"/);
  assert.match(page, /rel="noopener noreferrer"/);
  assert.match(page, /target="_blank"/);
});
