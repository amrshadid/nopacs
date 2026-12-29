// SPDX-License-Identifier: Apache-2.0

import Link from 'next/link';
import { ArrowRight, AudioLines, BadgeCheck, Bot, Braces, Database, Monitor, Package, Radio, RefreshCw, ScanFace, ShieldCheck, Workflow } from 'lucide-react';
import { InstallTabs } from '@/components/install-tabs';
import { Mermaid } from '@/components/mdx/mermaid';
import { Spotlight } from '@/components/spotlight';
import { siteDescription, siteUrl } from '@/lib/shared';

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
      keywords: 'DICOM, medical imaging, imaging archive, DICOMweb, de-identification, defacing, MCP, AI assistant, FHIR, PACS',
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
  { title: 'Run a pipeline', href: '/docs/use/webhooks', icon: Workflow, text: 'Receive signed webhooks and start work when an arrival settles.' },
  { title: 'Set up storage', href: '/docs/operate/running', icon: Database, text: 'Configure tenants, storage locations, receivers and access keys.' },
  { title: 'Follow a runbook', href: '/docs/operate/runbooks/01-install-for-production', icon: BadgeCheck, text: 'Install for production, back up, upgrade: each job with its check and its undo.' },
];

// What the program does, each with where it is shown and how it is checked.
// Every line here must stay true of the program and of the page it links;
// no claim about another product.
const proven = [
  {
    title: 'Masked keys', icon: Bot, href: '/docs/concepts/security#keys-for-ai-agents-masked-keys',
    text: 'A masked key is never answered an original value, and is refused whatever chooses where data goes.',
    proof: 'a test seeds identifiers and searches every surface such a key reaches.',
  },
  {
    title: 'De-identification that fails closed', icon: ShieldCheck, href: '/docs/concepts/deidentification',
    text: 'A file the profile cannot process, or where a removed value is found again, is held with its reason, never archived.',
    proof: 'checked with pydicom and dcmtk on public test files.',
  },
  {
    title: 'Faces removed at reception', icon: ScanFace, href: '/docs/use/defacing',
    text: 'Head MR and CT can lose the face and ears before they are archived. Check a sample from each scanner.',
    proof: 'run on public head scans, the brain left as it was.',
  },
  {
    title: 'An audit that can be verified', icon: AudioLines, href: '/docs/concepts/security#audit-and-sealing',
    text: 'Every access and change is recorded under its key, sealed in a hash chain and exported as DICOM audit messages.',
    proof: 'a changed or removed entry fails the verification.',
  },
  {
    title: 'The whole lifecycle', icon: RefreshCw, href: '/docs/concepts/lifecycle',
    text: 'Retention with holds, replicas that repair damaged copies, corrections with undo, a catalog rebuilt from the storages.',
    proof: 'each step run against dcmtk, pydicom, Postgres and S3 servers.',
  },
  {
    title: 'Two static programs', icon: Package, href: '/docs/start/install',
    text: 'Written in Go with no CGO, no plugin runtime and no cluster to run. It works on a laptop or without a network.',
    proof: 'tested on Linux, macOS and Windows.',
  },
];

// Real calls and answers of nopacs mcp, cut from the session the
// documentation records (docs/images/screens/mcp-session.txt).
const session = [
  { dir: '→', line: 'search  Modality == "CT", count' },
  { dir: '←', line: '1 series · CT · 65 instances · labels, no names' },
  { dir: '→', line: 'series_metadata  PatientName, of a study kept as received' },
  { dir: '←', line: 'PERMISSION_DENIED: a masked key is never answered an original value', refused: true },
  { dir: '→', line: 'view_images  the CT, window lung' },
  { dir: '←', line: '8 labeled tiles: drawn only because the pixels are known clean' },
  { dir: '→', line: 'manage_settings  a change' },
  { dir: '←', line: 'a preview and a confirm token: nothing changes until a second call' },
];

// The same chart as the README's, each arrow named by what goes along it:
// images come in one way; queries, questions, records and files are
// exchanged, so those arrows have a head at each end.
// "wide" is the site's own class: see components/mdx/mermaid.tsx.
const pad = '&nbsp;'.repeat(30);
const architecture = `flowchart TB
  scan("<b>Modalities & archives</b><br><small>C-STORE or STOW-RS</small>"):::outside
  apps("<b>Viewers & services</b><br><small>DICOMweb or application API</small>"):::outside
  agent("<b>AI assistants</b><br><small>MCP via the nopacs client</small>"):::outside
  server("<b>nopacs server</b><br><small>${pad}DICOM reception, tenant access, catalog queries and events${pad}</small>"):::core
  db("<b>Tenant catalog</b><br><small>SQLite or PostgreSQL</small>"):::store
  gap(( )):::hidden
  objects("<b>DICOM objects</b><br><small>Directory or S3 storage</small>"):::store
  scan -->|images in| server
  apps <-->|queries · answers| server
  agent <-->|questions · answers| server
  server <-->|records| db
  server ~~~ gap
  server <-->|files| objects
  classDef outside fill:#e5f2e9,stroke:#86af94,color:#29533b
  classDef core fill:#395f49,stroke:#395f49,color:#ffffff
  classDef store fill:#eff4f0,stroke:#a5b7aa,color:#263e30
  classDef hidden fill:none,stroke:none
  linkStyle 0,1,2,3,5 stroke:#577863,stroke-width:2px
  class server wide`;

// The page each box of the chart opens.
const architectureLinks = {
  scan: '/docs/use/receiving',
  apps: '/docs/api/overview',
  agent: '/docs/use/ask-your-archive',
  server: '/docs/develop/architecture',
  db: '/docs/operate/database',
  objects: '/docs/concepts/archive',
};

export default function HomePage() {
  return (
    <main className="docs-home">
      <Spotlight selector=".workflow-grid" />
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd) }} />
      <section className="docs-hero">
        <div>
          <h1>Build with <span className="brand-name">nopacs</span></h1>
          <p>A medical imaging archive for viewers, pipelines and AI assistants. Receive DICOM, de-identify it, keep it whole and serve it through one API with keys.</p>
          <div className="hero-links">
            <Link className="primary-link" href="/docs/start/first-archive">Create your first archive <ArrowRight size={16} /></Link>
            <Link href="/docs/api/overview">Explore the API <ArrowRight size={15} /></Link>
          </div>
        </div>
        <InstallTabs />
      </section>

      <section aria-labelledby="assistant-heading" className="assistant-panel">
        <div>
          <h2 id="assistant-heading">Ask your archive, without a name</h2>
          <p>
            <code>nopacs mcp</code> lets an AI assistant browse the catalog, search, look at images and, previewing each
            change, help run the archive. It works only with a masked key: the server answers it de-identified values
            alone, whatever the assistant is told, and every call is in the audit.
          </p>
          <div className="hero-links">
            <Link className="primary-link" href="/docs/use/mcp">Connect an assistant <ArrowRight size={16} /></Link>
            <Link href="/docs/use/ask-your-archive">See what it sees <ArrowRight size={15} /></Link>
          </div>
        </div>
        <div>
          <div className="session-window">
            <div className="install-terminal-bar">
              <span className="install-dots" aria-hidden><i /><i /><i /></span>
              <span className="install-terminal-name">nopacs mcp · masked key</span>
              <Link className="session-real" href="/docs/use/ask-your-archive#a-recorded-session">the real session <ArrowRight size={13} /></Link>
            </div>
            <ul className="session" aria-label="Calls of an assistant and the archive's answers">
              {session.map(({ dir, line, refused }) => (
                <li key={line} className={refused ? 'refused' : dir === '←' ? 'answer' : 'call'}><span>{dir}</span><span>{line}</span></li>
              ))}
            </ul>
          </div>
          <p className="limits-note">
            What it does not protect: what the assistant reads goes to its model&apos;s vendor, and de-identified data can
            still point to a person. <Link href="/docs/use/mcp#what-masking-protects-and-what-it-does-not">The whole account</Link>
          </p>
        </div>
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

      <section aria-labelledby="proven-heading">
        <div className="section-heading">
          <h2 id="proven-heading">Built in, each with its proof</h2>
          <Link href="/docs/reference/evidence">What proves each claim <ArrowRight size={15} /></Link>
        </div>
        <div className="workflow-grid">
          {proven.map(({ title, href, text, proof, icon: Icon }) => (
            <Link href={href} key={href} className="workflow-link">
              <Icon size={23} strokeWidth={1.6} aria-hidden />
              <h3>{title}</h3><p>{text}</p>
              <p className="proof"><b>Proof:</b> {proof}</p>
            </Link>
          ))}
        </div>
      </section>

      <section aria-labelledby="architecture-heading">
        <div className="section-heading">
          <h2 id="architecture-heading">How it fits together</h2>
          <Link href="/docs/develop/architecture">Explore the architecture <ArrowRight size={15} /></Link>
        </div>
        <p className="section-lead">
          A sender is told success only once its file is safe on the server&apos;s disk. What cannot be archived is held in
          quarantine with its reason until a person decides.
        </p>
        <Mermaid chart={architecture} tools={false} flow links={architectureLinks} />
      </section>

      <section aria-labelledby="reference-heading">
        <h2 id="reference-heading">Reference and operations</h2>
        <div className="reference-links">
          {[
            ['Command line', '/docs/use/command-line'], ['API methods', '/docs/reference/api'],
            ['DICOM conformance', '/docs/reference/conformance'], ['Roles and access', '/docs/use/by-role'],
            ['Known limits', '/docs/reference/support-policy'], ['Backup and restore', '/docs/operate/backup'],
          ].map(([label, href]) => <Link href={href} key={href}>{label} <ArrowRight size={14} /></Link>)}
        </div>
      </section>

      <footer className="docs-home-footer">
        <span>Built on <a href="https://go-dicom.shadid.dev/">go-dicom</a> · Apache 2.0 · Not a cleared medical device</span>
        <Link href="/docs/develop/contributing">Contribute</Link>
        <a href="https://github.com/amrshadid/nopacs/issues">Issues and questions</a>
        <Link href="/docs/develop/security">Report a vulnerability</Link>
      </footer>
    </main>
  );
}
