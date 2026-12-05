'use client';
// How to install, a tab per way. There is no release yet, so the two ways are
// building from the source and running the container image.
import { useState } from 'react';

type Way = 'source' | 'container';

const tabs: { id: Way; label: string }[] = [
  { id: 'source', label: 'From source' },
  { id: 'container', label: 'Container' },
];

function Code({ children }: { children: string }) {
  return (
    <pre className="border-2 rule bg-[var(--ground)] overflow-x-auto p-3 font-mono text-[0.8125rem] leading-relaxed whitespace-pre">
      {children}
    </pre>
  );
}

function Panel({ id }: { id: Way }) {
  switch (id) {
    case 'source':
      return (
        <>
          <p className="mb-2 text-sm">
            Go 1.26 or later and nothing else: the two programs are pure Go, with no C compiler and no libraries.
          </p>
          <Code>
            {`git clone https://github.com/amrshadid/nopacs
cd nopacs
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs-server version`}
          </Code>
          <p className="mt-3 text-xs text-[var(--ink-2)]">
            <code className="font-mono">nopacs-server</code> is the server; <code className="font-mono">nopacs</code> is the
            command line and the interactive program.
          </p>
        </>
      );
    case 'container':
      return (
        <>
          <p className="mb-2 text-sm">Make an installation in a volume, then serve it:</p>
          <Code>
            {`docker volume create nopacs-data
docker run --rm -v nopacs-data:/var/lib/nopacs \\
  ghcr.io/amrshadid/nopacs init`}
          </Code>
          <p className="mt-3 text-xs text-[var(--ink-2)]">
            The install page gives the full run command, with ports and limits; the image is published with the first
            release.
          </p>
        </>
      );
  }
}

export function InstallTabs() {
  const [active, setActive] = useState<Way>('source');

  return (
    <div>
      <div role="tablist" aria-label="Install by" className="flex border-2 border-b-0 rule">
        {tabs.map(({ id, label }, i) => (
          <button
            key={id}
            role="tab"
            type="button"
            aria-selected={active === id}
            onClick={() => setActive(id)}
            className={`flex flex-1 items-center justify-center gap-1.5 px-2 py-2 font-mono text-xs font-medium tracking-wide uppercase ${
              i > 0 ? 'border-l-2 rule' : ''
            } ${active === id ? 'bg-[var(--ink)] text-[var(--sheet)]' : 'hover:bg-[var(--red-wash)]'}`}
          >
            {label}
          </button>
        ))}
      </div>
      <div role="tabpanel" className="border-2 rule p-4">
        <Panel id={active} />
      </div>
    </div>
  );
}
