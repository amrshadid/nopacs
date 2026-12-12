import Link from 'next/link';
import { ArrowRight } from 'lucide-react';
import { Mermaid } from '@/components/mdx/mermaid';
import { GoLogo } from '@/components/go-logo';
import { InstallTabs } from '@/components/install-tabs';
import { basePath, siteDescription, siteUrl } from '@/lib/shared';

// Structured data: what search engines read to describe NoPACs as software.
const jsonLd = {
  '@context': 'https://schema.org',
  '@graph': [
    {
      '@type': 'SoftwareSourceCode',
      name: 'NoPACs',
      description: siteDescription,
      url: `${siteUrl}/`,
      codeRepository: 'https://github.com/amrshadid/nopacs',
      programmingLanguage: 'Go',
      license: 'https://www.apache.org/licenses/LICENSE-2.0',
      keywords: 'DICOM, medical imaging, imaging archive, DICOMweb, de-identification, defacing, MCP, AI assistant, masked keys, FHIR, PACS',
    },
    {
      '@type': 'SoftwareApplication',
      name: 'NoPACs',
      applicationCategory: 'HealthApplication',
      operatingSystem: 'macOS, Linux, Windows',
      description: siteDescription,
      url: `${siteUrl}/`,
      license: 'https://www.apache.org/licenses/LICENSE-2.0',
      offers: { '@type': 'Offer', price: '0', priceCurrency: 'USD' },
    },
  ],
};

// The landing page, drawn as a sheet of a manual, as shadid.dev and its games are.

const contents = [
  { title: 'Why NoPACs', href: '/docs/start/why', note: 'what to build on it' },
  { title: 'Install', href: '/docs/start/install', note: 'the two programs, or the image' },
  { title: 'A first archive', href: '/docs/start/first-archive', note: 'end to end' },
  { title: 'The archive by role', href: '/docs/use/by-role', note: 'reader, writer, operator, admin' },
  { title: 'Command line', href: '/docs/use/command-line', note: 'every command' },
  { title: 'API reference', href: '/docs/reference/api', note: 'every service and method' },
  { title: 'Conformance', href: '/docs/reference/conformance', note: 'the DICOM statement' },
  { title: 'Source and contributing', href: '/docs/develop/source', note: 'a tour of the code' },
];

// The reader paths, where the library's page lists what it covers.
const features = [
  {
    n: '1',
    title: 'Use',
    href: '/docs/use/by-role',
    text: 'For people who were given a key: what a reader, writer, operator and admin can do, each task as a flow with its commands.',
  },
  {
    n: '2',
    title: 'Deploy',
    href: '/docs/start/install',
    text: 'For whoever sets it up: install the programs or the image, choose a database, make a first archive, check the server is up.',
  },
  {
    n: '3',
    title: 'Administer',
    href: '/docs/operate/settings',
    text: 'For whoever keeps it running: settings, backup, replicas, storage, upgrades, and what to do on each signal.',
  },
  {
    n: '4',
    title: 'Build on it',
    href: '/docs/api/overview',
    text: 'For developers: the gRPC and Connect API, the Python and TypeScript clients, DICOMweb, FHIR, webhooks and MCP.',
  },
  {
    n: '5',
    title: 'In depth',
    href: '/docs/concepts/lifecycle',
    text: 'For whoever must trust it: the lifecycle of a file, the security model, de-identification, the conformance statement.',
  },
  {
    n: '6',
    title: 'Source and contributing',
    href: '/docs/develop/source',
    text: 'For contributors: a tour of the source, the architecture and databases, testing, the gates, and how to send a change.',
  },
];

// What the program does, each with where it is shown and how it is checked.
// Every line here must stay true of the program and of the page it links;
// no claim about another product.
const proven = [
  {
    title: 'Masked keys for AI assistants',
    href: '/docs/concepts/security#keys-for-ai-agents-masked-keys',
    text: 'A masked key is never answered an original value, and is refused whatever chooses where data goes. The server enforces it for every client.',
    proof: 'A test seeds identifiers and searches every surface a masked key reaches.',
  },
  {
    title: 'De-identification that fails closed',
    href: '/docs/concepts/deidentification',
    text: 'A file the profile cannot process, or in which a removed value is found again by a second reading, is held in quarantine with its reason, never archived.',
    proof: 'Checked with pydicom and dcmtk on public test files.',
  },
  {
    title: 'Faces removed at reception',
    href: '/docs/use/defacing',
    text: 'Head MR and CT can have the face and ears removed before they are archived; a series that cannot be defaced is held, not kept with a face.',
    proof: 'Proven on public head scans, the brain left as it was.',
  },
  {
    title: 'An audit that can be verified',
    href: '/docs/concepts/security#audit-and-sealing',
    text: 'Every access and change is recorded under its key; entries are sealed in a hash chain that nopacs audit verify recomputes, and exported as DICOM audit messages.',
    proof: 'A changed or removed entry fails the verification.',
  },
  {
    title: 'The whole lifecycle in one core',
    href: '/docs/concepts/lifecycle',
    text: 'Retention with holds, replicas that repair damaged copies, rejection notes, corrections with undo, and a catalog rebuilt from the storages.',
    proof: 'Each step proven against dcmtk, pydicom, Postgres and S3 servers.',
  },
  {
    title: 'Two static programs',
    href: '/docs/start/install',
    text: 'Written in Go with no CGO: no JVM, no plugin runtime, no cluster to run. It runs on a laptop or air-gapped. Apache License 2.0.',
    proof: 'Tested on Linux, macOS and Windows, and on 32-bit.',
  },
];

// Real calls and answers of nopacs mcp, cut from the session the
// documentation records (docs/images/screens/mcp-session.txt).
const session = [
  { dir: '→', line: 'search  Modality == "CT", count' },
  { dir: '←', line: '1 series · CT · 65 instances · labels, no names' },
  { dir: '→', line: 'series_metadata  PatientName, of a study kept as received' },
  { dir: '←', line: 'PERMISSION_DENIED: a masked key is never answered an original value', red: true },
  { dir: '→', line: 'contact_sheet  the CT, window lung' },
  { dir: '←', line: '8 labeled tiles: drawn only because the pixels are known clean' },
  { dir: '→', line: 'manage_settings  a change' },
  { dir: '←', line: 'a preview and a confirm token: nothing changes until a second call' },
];

const architecture = `flowchart LR
  S(["Scanners and PACS"]) -->|"DIMSE · STOW-RS"| R["Receivers<br/>closed to callers<br/>they do not list"]
  R --> P["Pipeline<br/>verify · de-identify<br/>check after"]
  P --> T[("Storages<br/>directory or S3")]
  P --> C[("Catalog<br/>patient · study · series")]
  P -.->|"cannot be archived"| Q["Quarantine<br/>with its reason"]
  C --> A["API with keys<br/>gRPC · Connect<br/>DICOMweb · FHIR · MCP"]
  T --> A
  A --> V(["Viewers, platforms,<br/>people"])
  classDef core fill:#f3e9e6,stroke:#c8201a,stroke-width:2px,color:#141414
  class P core`;

export default function HomePage() {
  return (
    <main className="sheet-ground flex flex-1 flex-col px-3 py-6 sm:px-6">
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd) }} />
      <div className="sheet-label mx-auto mb-3 flex w-full max-w-6xl justify-between">
        <span>NOPACS(1)</span>
        <span className="hidden sm:inline">Archive Manual · Sheet 1 of 1</span>
        <span>NOPACS(1)</span>
      </div>

      <div className="sheet mx-auto w-full max-w-6xl">
        {/* The title block. */}
        <section className="overflow-hidden border-b-2 rule px-5 pt-10 pb-8 sm:px-10">
          <h1 className="wordmark" aria-label="NoPACs">
            <span className="solid block" aria-hidden>
              NoPACs
            </span>
            <span className="cut" aria-hidden>
              NoPACs
            </span>
            <span className="section-line" aria-hidden />
          </h1>
          <div className="mt-8 flex flex-col justify-between gap-6 md:flex-row md:items-end">
            <p className="max-w-2xl text-2xl leading-snug font-semibold sm:text-3xl" style={{ fontStretch: '108%' }}>
              A medical imaging archive,{' '}
              <span className="underline decoration-[var(--red)] decoration-2 underline-offset-4">
                from the scanner to the API
              </span>{' '}
              and to your AI assistant, without a name.
            </p>
            <div className="flex max-w-xs flex-col gap-3 md:items-end">
              <a href="https://go.dev" className="inline-flex items-center gap-2 border-2 rule bg-[var(--sheet)] px-3 py-1.5 font-mono text-sm font-medium" title="Written in Go">
                <GoLogo className="h-6 w-auto" />
                100% Go · no CGO
              </a>
            <p className="text-sm text-[var(--ink-2)] md:text-right">
              Two static programs. Section line <b className="text-[var(--red)]">A–A</b>: what arrives above,
              what is kept below.
            </p>
            </div>
          </div>
        </section>

        {/* AI assistants, with masked keys. */}
        <section className="border-b-2 rule">
          <div className="sheet-label border-b-2 rule px-5 py-3 sm:px-10">AI assistants · Model Context Protocol · masked keys</div>
          <div className="grid md:grid-cols-[1fr_1.15fr]">
            <div className="min-w-0 border-b-2 rule p-5 sm:p-10 md:border-r-2 md:border-b-0">
              <h2 className="mb-3 text-3xl font-bold" style={{ fontStretch: '112%' }}>
                Ask your archive. It never sees a name.
              </h2>
              <p className="mb-4 max-w-xl text-[var(--ink-2)]">
                <code className="font-mono text-[0.9rem]">nopacs mcp</code> lets an AI assistant browse the catalog,
                search, look at a series&apos; images and, previewing each change, help run the archive. It runs only
                with a masked key: the server answers it de-identified values alone and refuses whatever chooses where
                data goes, whatever the assistant is told. Every call it makes is in the audit, marked masked.
              </p>
              <div className="mb-5 border-2 rule bg-[var(--ink)] p-4 font-mono text-[0.8rem] leading-relaxed text-[#f3efe6]">
                <p className="mb-2 text-[#b9b2a4]">$ nopacs --context assistant mcp</p>
                {session.map(({ dir, line, red }, i) => (
                  <p key={i} className={red ? 'text-[#ff7a6e]' : dir === '→' ? 'text-[#f3efe6]' : 'text-[#b9b2a4]'}>
                    <span className="mr-2">{dir}</span>
                    {line}
                  </p>
                ))}
              </div>
              <div className="flex flex-wrap gap-3">
                <Link href="/docs/use/mcp" className="btn btn-red">
                  AI assistants over MCP <ArrowRight className="size-4" />
                </Link>
                <Link href="/docs/use/ask-your-archive" className="btn">
                  Ask your archive
                </Link>
              </div>
            </div>
            <div className="hatch flex min-w-0 flex-col gap-4 p-5 sm:p-10">
              <figure className="border-2 rule bg-[var(--sheet)] p-2">
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img
                  src={`${basePath}/images/screens/masked-catalog.svg`}
                  alt="The same catalog listing twice: a plain key sees the modality and description of a study kept as received; the masked key sees withheld."
                  className="w-full"
                />
                <figcaption className="mt-2 text-sm text-[var(--ink-2)]">
                  Fig. 1. One listing, a plain key then a masked key: the study kept as received reads
                  &ldquo;withheld&rdquo;. Real output of the program, on synthetic data.
                </figcaption>
              </figure>
              <div className="border-2 rule bg-[var(--sheet)] p-4 text-sm">
                <p className="sheet-label mb-2 text-[var(--red)]">What it does not protect</p>
                <p className="text-[var(--ink-2)]">
                  What the assistant reads goes to its model&apos;s vendor. Masking keeps that to the de-identified
                  archive; whether the vendor may see even that is your decision. De-identified data can still point to
                  a person. A head scan is drawn for it only once{' '}
                  <Link href="/docs/use/defacing" className="underline decoration-[var(--red)] decoration-2 underline-offset-2">
                    defacing
                  </Link>{' '}
                  removed the face, unless an administrator allows it.{' '}
                  <Link
                    href="/docs/use/mcp#what-masking-protects-and-what-it-does-not"
                    className="font-semibold text-[var(--ink)] underline decoration-[var(--red)] decoration-2 underline-offset-2"
                  >
                    The whole account →
                  </Link>
                </p>
              </div>
            </div>
          </div>
        </section>

        {/* Built in, and proven. */}
        <section className="border-b-2 rule">
          <div className="sheet-label border-b-2 rule px-5 py-3 sm:px-10">Built in, and proven from outside</div>
          <div className="grid sm:grid-cols-2 lg:grid-cols-3">
            {proven.map(({ title, href, text, proof }, i) => (
              <Link
                key={title}
                href={href}
                className={`card-link group flex flex-col border-b-2 rule p-5 sm:p-8 ${i % 3 !== 2 ? 'lg:border-r-2' : 'lg:border-r-0'} ${i % 2 === 0 ? 'sm:border-r-2' : 'sm:border-r-0'}`}
              >
                <h3 className="mb-2 flex items-center gap-2 text-xl font-bold" style={{ fontStretch: '110%' }}>
                  {title}
                  <ArrowRight className="size-4 text-[var(--red)] opacity-0 transition-opacity group-hover:opacity-100" />
                </h3>
                <p className="mb-3 text-sm text-[var(--ink-2)]">{text}</p>
                <p className="mt-auto text-xs font-semibold text-[var(--ink)]">
                  <span className="text-[var(--red)]">Proof · </span>
                  {proof}
                </p>
              </Link>
            ))}
          </div>
        </section>

        {/* Start here, and the contents. */}
        <section className="grid md:grid-cols-2">
          <div className="min-w-0 border-b-2 rule p-5 sm:p-10 md:border-r-2 md:border-b-0">
            <div className="mb-6 flex flex-wrap gap-3">
              <Link href="/docs" className="btn btn-red text-lg">
                Read the docs <ArrowRight className="size-4" />
              </Link>
              <Link href="/docs/reference/api" className="btn text-lg">
                API reference
              </Link>
            </div>
            <h2 className="mb-3 text-lg font-bold">Install</h2>
            <InstallTabs />
          </div>
          <div className="p-5 sm:p-10">
            <h2 className="mb-3 border-b-2 rule pb-2 text-lg font-bold">Contents</h2>
            <ul className="space-y-3">
              {contents.map(({ title, href, note }) => (
                <li key={title}>
                  <Link href={href} className="leader group">
                    <span className="text-lg font-semibold group-hover:text-[var(--red)]">{title}</span>
                    <span className="text-sm text-[var(--ink-2)]">{note}</span>
                  </Link>
                </li>
              ))}
            </ul>
            <p className="mt-6 text-sm text-[var(--ink-2)]">
              Receives DICOM, de-identifies it, routes it to a storage, catalogs it as patient, study and series, and
              serves it through an API with keys. Not a cleared medical device.
            </p>
          </div>
        </section>

        {/* Who it is for. */}
        <section className="border-t-2 rule">
          <div className="sheet-label border-b-2 rule px-5 py-3 sm:px-10">Who it is for</div>
          <div className="grid sm:grid-cols-2 lg:grid-cols-3">
            {features.map(({ n, title, href, text }, i) => (
              <Link
                key={title}
                href={href}
                className={`card-link group block border-b-2 rule p-5 sm:p-8 ${i % 3 !== 2 ? 'lg:border-r-2' : 'lg:border-r-0'} ${i % 2 === 0 ? 'sm:border-r-2' : ''}`}
              >
                <p className="sheet-label mb-2">§ {n}</p>
                <h3 className="mb-2 flex items-center gap-2 text-xl font-bold" style={{ fontStretch: '110%' }}>
                  {title}
                  <ArrowRight className="size-4 text-[var(--red)] opacity-0 transition-opacity group-hover:opacity-100" />
                </h3>
                <p className="text-sm text-[var(--ink-2)]">{text}</p>
              </Link>
            ))}
          </div>
        </section>

        {/* How it fits together. */}
        <section className="p-5 sm:p-10">
          <h2 className="mb-2 text-2xl font-bold">How it fits together</h2>
          <p className="mb-6 max-w-2xl text-[var(--ink-2)]">
            A file arrives at a receiver that lists its callers, passes the pipeline that verifies and de-identifies it,
            and lands in a storage and the catalog. The sender is told success only once the file is synced to disk on
            the server; what cannot be archived is held there in quarantine with its reason until a person decides.
          </p>
          <div className="hatch border-2 rule p-1.5 sm:p-6">
            <div className="border-2 rule bg-[var(--sheet)] px-1.5 pb-4 sm:px-3">
              <Mermaid chart={architecture} />
            </div>
          </div>
          <div className="mt-3 flex flex-col justify-between gap-2 text-sm text-[var(--ink-2)] sm:flex-row">
            <p>Fig. 2. One reception, from sender to reader. Red: where the file is checked.</p>
            <Link
              href="/docs/develop/architecture"
              className="font-semibold text-[var(--ink)] underline decoration-[var(--red)] decoration-2 underline-offset-4"
            >
              The architecture →
            </Link>
          </div>
        </section>

        {/* Built on go-dicom. */}
        <section className="border-t-2 rule">
          <div className="sheet-label border-b-2 rule px-5 py-3 sm:px-10">Built on go-dicom</div>
          <div className="grid md:grid-cols-[1.4fr_1fr]">
            <div className="min-w-0 border-b-2 rule p-5 sm:p-10 md:border-r-2 md:border-b-0">
              <p className="sheet-label mb-2">Foundation · DICOM in pure Go</p>
              <h3 className="mb-3 text-3xl font-bold" style={{ fontStretch: '115%' }}>
                go-dicom
              </h3>
              <p className="mb-4 max-w-xl text-[var(--ink-2)]">
                NoPACs parses, writes, sends and receives no DICOM with code of its own. Every file it reads, every
                association it answers and every header it indexes goes through go-dicom, the Go library for DICOM
                files, networking and DICOMweb.
              </p>
              <ul className="mb-6 space-y-1.5 text-sm">
                {[
                  ['network', 'the associations of receivers and senders'],
                  ['dicomweb', 'STOW-RS in, QIDO-RS and WADO-RS out'],
                  ['anonymize · compress', 'de-identification and pixel work'],
                  ['dataset · filereader', 'every header it reads and indexes'],
                ].map(([pkg, what]) => (
                  <li key={pkg} className="leader">
                    <code className="font-mono text-[0.8125rem] font-medium">{pkg}</code>
                    <span className="text-[var(--ink-2)]">{what}</span>
                  </li>
                ))}
              </ul>
              <div className="flex flex-wrap gap-3">
                <a href="https://go-dicom.shadid.dev/" className="btn">
                  go-dicom documentation <ArrowRight className="size-4" />
                </a>
                <a href="https://github.com/amrshadid/go-dicom" className="btn">
                  github.com/amrshadid/go-dicom
                </a>
              </div>
            </div>
            <div className="hatch flex flex-col justify-between gap-6 p-5 sm:p-10">
              <div className="border-2 rule bg-[var(--sheet)] p-4 text-sm">
                <p className="sheet-label mb-2 text-[var(--red)]">Notice</p>
                <p className="text-[var(--ink-2)]">
                  NoPACs is not a cleared medical device. Its first pre-release, v0.1.0-rc.1, is for trying it: send it
                  only synthetic or public test data until you have checked a profile.
                </p>
              </div>
              <div className="border-2 rule bg-[var(--sheet)] p-4 text-sm">
                <p className="mb-1 font-semibold">Where is the source?</p>
                <p className="text-[var(--ink-2)]">
                  The{' '}
                  <Link
                    href="/docs/develop/source"
                    className="underline decoration-[var(--red)] decoration-2 underline-offset-2"
                  >
                    tour of the source
                  </Link>{' '}
                  says what each folder holds and how a request flows through it.
                </p>
              </div>
            </div>
          </div>
        </section>

        {/* Open to contributors. */}
        <section className="border-t-2 rule p-5 sm:p-10">
          <h2 className="mb-2 text-2xl font-bold">Open to contributors</h2>
          <p className="mb-6 max-w-2xl text-[var(--ink-2)]">
            Bug reports, feature requests, fixes, tests and documentation are all welcome. Each kind of report has its
            place:
          </p>
          <div className="grid gap-0 border-2 rule sm:grid-cols-2 lg:grid-cols-4">
            {[
              {
                label: 'A bug',
                href: 'https://github.com/amrshadid/nopacs/issues/new',
                go: 'Open a bug report',
              },
              {
                label: 'A feature',
                href: 'https://github.com/amrshadid/nopacs/issues/new',
                go: 'Request a feature',
              },
              {
                label: 'A question',
                href: 'https://github.com/amrshadid/nopacs/issues',
                go: 'Ask in an issue',
              },
              {
                label: 'A vulnerability',
                href: 'https://github.com/amrshadid/nopacs/security/advisories/new',
                go: 'Report it privately',
                red: true,
              },
            ].map(({ label, href, go, red }, i) => (
              <a
                key={label}
                href={href}
                className={`card-link group block p-5 ${i > 0 ? 'border-t-2 sm:border-t-0' : ''} ${i % 2 === 1 ? 'sm:border-l-2' : ''} ${i > 1 ? 'sm:border-t-2 lg:border-t-0' : ''} ${i === 2 ? 'lg:border-l-2' : ''} rule`}
              >
                <p className={`sheet-label mb-2 ${red ? 'text-[var(--red)]' : ''}`}>{label}</p>
                <p className="flex items-center gap-1.5 font-semibold">
                  {go} <ArrowRight className="size-4 transition-transform group-hover:translate-x-0.5" />
                </p>
              </a>
            ))}
          </div>
          <p className="mt-4 text-sm text-[var(--ink-2)]">
            Never include real patient data in a report. Read how to send a change first;{' '}
            <Link href="/docs/develop/contributing" className="font-semibold text-[var(--ink)] underline decoration-[var(--red)] decoration-2 underline-offset-4">
              how to contribute →
            </Link>
          </p>
        </section>
      </div>

      <div className="sheet-label mx-auto mt-3 flex w-full max-w-6xl justify-between">
        <span>Apache License 2.0</span>
        <a href="https://github.com/amrshadid/nopacs" className="hover:text-[var(--red)]">
          github.com/amrshadid/nopacs
        </a>
      </div>
    </main>
  );
}
