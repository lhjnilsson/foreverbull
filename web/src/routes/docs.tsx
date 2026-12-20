import { useId } from "react";
import { Link, NavLink, Outlet, useOutletContext, useParams } from "react-router-dom";
import manifestJson from "../generated/docs.json";
import { Detail, DetailHeading, H2, rowActive, rowClass } from "../components/fb";
import { docsCopy } from "../docs-copy";
import { markdownProseClass, renderBlocks } from "../markdown-view";
import { parseManifest, type DocsManifest } from "../manifest";
import { safeHref } from "../markdown";
import { docsPath } from "../shell";

const manifest = parseManifest(manifestJson);

type DocsContext = { manifest: DocsManifest };

function useManifest(): DocsManifest {
  return useOutletContext<DocsContext>().manifest;
}

function safeAnchor(id: string | undefined): string | undefined {
  if (id && /^[a-z0-9][a-z0-9-]*$/.test(id)) return id;
  return undefined;
}

function ExternalLink({ href, title, children }: { href: string; title?: string; children: string }) {
  const safe = safeHref(href);
  if (!safe) return null;
  return (
    <a href={safe} target="_blank" rel="noopener noreferrer" title={title} className="text-primary">
      {children}
      <span className="sr-only">{docsCopy.newTab}</span>
    </a>
  );
}

function DocsNotice({ text }: { text: string }) {
  return (
    <Detail k="docs-notice">
      <DetailHeading title={docsCopy.title} mono={false} />
      <p className="max-w-xl text-muted-foreground">{text}</p>
    </Detail>
  );
}

function DocsSidebar({ manifest }: { manifest: DocsManifest }) {
  return (
    <section className="flex h-full min-h-0 w-80 shrink-0 flex-col overflow-hidden border-r bg-background">
      <header className="flex h-16 shrink-0 items-center border-b px-5">
        <div className="flex items-baseline gap-2.5">
          <h1 className="text-base font-semibold">
            <Link to={docsPath}>{docsCopy.title}</Link>
          </h1>
          <span className="font-mono text-xs text-muted-foreground">{manifest.docs.length}</span>
        </div>
      </header>
      <nav aria-label="Docs" className="min-h-0 flex-1 overflow-auto pb-4">
        {manifest.sections.map((section) => {
          const docs = manifest.docs.filter((doc) => doc.section === section.id);
          if (docs.length === 0) return null;
          return (
            <div key={section.id}>
              <h2 className="px-5 pb-1 pt-4 text-xs font-semibold uppercase text-muted-foreground">{section.title}</h2>
              <ul>
                {docs.map((doc) => (
                  <li key={doc.slug}>
                    <NavLink
                      to={`${docsPath}/${doc.slug}`}
                      className={({ isActive }) => `${rowClass} ${isActive ? rowActive : ""}`}
                    >
                      <span className="block text-sm font-medium leading-snug">{doc.title}</span>
                      {doc.summary ? (
                        <span className="mt-1 line-clamp-2 block text-xs text-muted-foreground">{doc.summary}</span>
                      ) : null}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </div>
          );
        })}
      </nav>
    </section>
  );
}

export function DocsShell() {
  if (!manifest) return <DocsNotice text={docsCopy.unavailable} />;
  if (manifest.docs.length === 0) return <DocsNotice text={docsCopy.empty} />;
  return (
    <>
      <DocsSidebar manifest={manifest} />
      <Outlet context={{ manifest } satisfies DocsContext} />
    </>
  );
}

export function DocsIndex() {
  const { manifest: docs } = useOutletContext<DocsContext>();
  return (
    <Detail k="docs-index">
      <DetailHeading title={docsCopy.title} mono={false} subtitle={docsCopy.intro} />
      {docs.sections.map((section) => {
        const entries = docs.docs.filter((doc) => doc.section === section.id);
        if (entries.length === 0) return null;
        return (
          <section key={section.id}>
            <H2>{section.title}</H2>
            <ul className="flex flex-col gap-4">
              {entries.map((doc) => (
                <li key={doc.slug}>
                  <Link className="text-primary" to={`${docsPath}/${doc.slug}`}>
                    {doc.title}
                  </Link>
                  {doc.summary ? <p className="mt-1 max-w-xl text-muted-foreground">{doc.summary}</p> : null}
                </li>
              ))}
            </ul>
          </section>
        );
      })}
    </Detail>
  );
}

function tocIndent(level: number): string {
  if (level <= 2) return "";
  if (level === 3) return "pl-3";
  return "pl-6";
}

export function DocsReader() {
  const tocId = useId();
  const docs = useManifest();
  const { slug = "" } = useParams();
  const doc = docs.docs.find((item) => item.slug === slug);
  if (!doc) {
    return (
      <Detail k="docs-missing">
        <DetailHeading title={docsCopy.title} mono={false} />
        <p className="text-muted-foreground">{docsCopy.notFound}</p>
        <p className="mt-4">
          <Link className="text-primary" to={docsPath}>
            {docsCopy.allDocs}
          </Link>
        </p>
      </Detail>
    );
  }
  const toc = doc.headings.filter((heading) => heading.level > 1 && safeAnchor(heading.id));
  const titleId = safeAnchor(doc.headings.find((heading) => heading.level === 1)?.id);
  return (
    <Detail k={doc.slug}>
      <DetailHeading title={doc.title} mono={false} id={titleId}>
        <div className="flex flex-wrap gap-4 text-sm">
          <ExternalLink href={doc.sourceUrl} title={doc.sourcePath}>
            {docsCopy.viewSource}
          </ExternalLink>
          <ExternalLink href={docs.repository}>{docsCopy.repository}</ExternalLink>
        </div>
      </DetailHeading>
      <div className="flex flex-col lg:grid lg:grid-cols-[minmax(0,42rem)_14rem] lg:items-start lg:gap-10">
        <article className={`${markdownProseClass} order-2 lg:order-1`}>{renderBlocks(doc.blocks, false, true)}</article>
        {toc.length > 0 ? (
          <nav
            aria-labelledby={tocId}
            className="order-1 mb-8 lg:sticky lg:top-0 lg:order-2 lg:mb-0 lg:max-h-[calc(100vh-6rem)] lg:overflow-auto"
          >
            <h2 id={tocId} className="mb-3 text-xs font-semibold uppercase text-muted-foreground">
              {docsCopy.onThisPage}
            </h2>
            <ul className="flex flex-col gap-1.5">
              {toc.map((heading) => (
                <li key={heading.id} className={tocIndent(heading.level)}>
                  <a className="text-muted-foreground hover:text-primary" href={`#${heading.id}`}>
                    {heading.text}
                  </a>
                </li>
              ))}
            </ul>
          </nav>
        ) : null}
      </div>
    </Detail>
  );
}
