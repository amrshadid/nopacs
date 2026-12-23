// SPDX-License-Identifier: Apache-2.0

'use client';

import Link from 'next/link';
import { ArrowRight, Terminal } from 'lucide-react';
import { CodeBlock } from 'fumadocs-ui/components/codeblock';
import { Tabs, Tab } from 'fumadocs-ui/components/tabs';

const examples = {
  Source: 'git clone https://github.com/amrshadid/nopacs\ncd nopacs\nCGO_ENABLED=0 go build -o bin/ \\\n  ./cmd/nopacs ./cmd/nopacs-server\nbin/nopacs-server version',
  Container: 'docker volume create nopacs-data\ndocker run --rm \\\n  -v nopacs-data:/var/lib/nopacs \\\n  ghcr.io/amrshadid/nopacs:0.1.0-rc.2 init',
};

export function InstallTabs() {
  return (
    <section className="install-example" aria-label="Install nopacs">
      <div className="example-title"><Terminal size={16} /> Install nopacs</div>
      <Tabs items={Object.keys(examples)} className="m-0 rounded-none border-x-0 shadow-none">
        {Object.entries(examples).map(([name, command]) => (
          <Tab key={name} value={name}>
            <CodeBlock className="rounded-none bg-transparent" viewportProps={{ className: 'px-4' }}>
              <pre><code>{command}</code></pre>
            </CodeBlock>
          </Tab>
        ))}
      </Tabs>
      <Link href="/docs/start/install">Installation requirements and binaries <ArrowRight size={14} /></Link>
    </section>
  );
}
