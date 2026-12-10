import Link from 'next/link';
import { ArrowRight, BookOpen, Braces, Database, Monitor, Radio, Workflow } from 'lucide-react';
import { InstallTabs } from '@/components/install-tabs';
import { basePath, siteDescription, siteUrl } from '@/lib/shared';

// Structured data: what search engines read to describe nopacs as software.
const jsonLd = {
  '@context': 'https://schema.org',
  '@graph': [
    {
      '@type': 'SoftwareSourceCode',
      name: 'nopacs',
      description: siteDescription,
      url: `${siteUrl}/`,
      codeRepository: 'https://github.com/amrshadid/nopacs',
      programmingLanguage: 'Go',
      license: 'https://www.apache.org/licenses/LICENSE-2.0',
      keywords: 'DICOM, medical imaging, imaging archive, DICOMweb, de-identification, FHIR, PACS',
    },
    {
      '@type': 'SoftwareApplication',
      name: 'nopacs',
      applicationCategory: 'HealthApplication',
      operatingSystem: 'macOS, Linux, Windows',
      description: siteDescription,
      url: `${siteUrl}/`,
      license: 'https://www.apache.org/licenses/LICENSE-2.0',
      offers: { '@type': 'Offer', price: '0', priceCurrency: 'USD' },
    },
  ],
};

const workflows = [
  { title: 'Receive a study', href: '/docs/use/receiving', icon: Radio, text: 'Connect a DICOM sender and follow a reception through verification.' },
  { title: 'Connect a viewer', href: '/docs/api/dicomweb', icon: Monitor, text: 'Find studies, read metadata and retrieve images with DICOMweb.' },
  { title: 'Build a client', href: '/docs/api/clients', icon: Braces, text: 'Call the archive from Python or TypeScript using generated clients.' },
  { title: 'Run a pipeline', href: '/docs/use/webhooks', icon: Workflow, text: 'Receive signed webhooks and trigger work when an arrival settles.' },
  { title: 'Set up storage', href: '/docs/operate/running', icon: Database, text: 'Configure tenants, storage locations, receivers and access keys.' },
  { title: 'Connect an assistant', href: '/docs/use/mcp', icon: BookOpen, text: 'Give an MCP host scoped access to archive tools with a masked key.' },
];

export default function HomePage() {
  return (
    <main className="docs-home">
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd) }} />
      <section className="docs-hero">
        <div>
          <h1>Build with <span className="brand-name">nopacs</span></h1>
          <p>A DICOM archive for imaging applications. Receive a study, query its metadata and connect your viewer, pipeline or agent.</p>
          <div className="hero-links">
            <Link className="primary-link" href="/docs/start/first-archive">Create your first archive <ArrowRight size={16} /></Link>
            <Link href="/docs/api/overview">Explore the API <ArrowRight size={15} /></Link>
          </div>
        </div>
        <InstallTabs />
      </section>

      <section aria-labelledby="workflow-heading">
        <div className="section-heading">
          <h2 id="workflow-heading">Integration guides</h2>
          <Link href="/docs">Browse all docs <ArrowRight size={15} /></Link>
        </div>
        <div className="workflow-grid">
          {workflows.map(({ title, href, text, icon: Icon }) => (
            <Link href={href} key={href} className="workflow-link">
              <Icon size={23} strokeWidth={1.6} aria-hidden />
              <h3>{title}</h3><p>{text}</p>
            </Link>
          ))}
        </div>
      </section>

      <section aria-labelledby="reference-heading">
        <h2 id="reference-heading">Reference and operations</h2>
        <div className="reference-links">
          {[
            ['Command line', '/docs/use/command-line'], ['API methods', '/docs/reference/api'],
            ['DICOM conformance', '/docs/reference/conformance'], ['Roles and access', '/docs/use/by-role'],
            ['Architecture', '/docs/develop/architecture'], ['Backup and restore', '/docs/operate/backup'],
          ].map(([label, href]) => <Link href={href} key={href}>{label} <ArrowRight size={14} /></Link>)}
        </div>
      </section>

      <details className="architecture-detail">
        <summary>How the backend fits together</summary>
        <img src={`${basePath}/images/backend.drawio.png`} width={1490} height={634}
          alt="Viewers, modalities and MCP clients connect to the nopacs server, which writes catalog records to SQLite or PostgreSQL and image files to a directory or S3." />
        <Link href="/docs/develop/architecture">Explore the architecture →</Link>
      </details>

      <footer className="docs-home-footer">
        <span>Built with <a href="https://go-dicom.shadid.dev/">go-dicom</a> · Apache 2.0</span>
        <Link href="/docs/develop/contributing">Contribute</Link>
        <a href="https://github.com/amrshadid/nopacs/issues">Issues and questions</a>
        <Link href="/docs/develop/security">Report a vulnerability</Link>
      </footer>
    </main>
  );
}
