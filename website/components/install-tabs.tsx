// SPDX-License-Identifier: Apache-2.0

'use client';

import Link from 'next/link';
import { ArrowRight, Check, Copy, Terminal } from 'lucide-react';
import { type KeyboardEvent, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';

const examples = {
  Source: 'git clone https://github.com/amrshadid/nopacs\ncd nopacs\nCGO_ENABLED=0 go build -o bin/ \\\n  ./cmd/nopacs ./cmd/nopacs-server\nbin/nopacs-server version',
  Container: 'docker volume create nopacs-data\ndocker run --rm \\\n  -v nopacs-data:/var/lib/nopacs \\\n  ghcr.io/amrshadid/nopacs:1.2.0 init',
};
type Name = keyof typeof examples;
const names = Object.keys(examples) as Name[];

// A line that goes on from the one before (the one before ends in a
// backslash) is shown without a prompt, as a shell shows it.
function lines(command: string) {
  const all = command.split('\n');
  return all.map((text, i) => ({ text, prompt: i === 0 || !all[i - 1].endsWith('\\') }));
}

// InstallTabs shows the ways to install as tabs over a terminal: the bar
// under the selected tab slides to it, the commands fade in, and the copy
// button copies the commands alone, without the prompts.
export function InstallTabs() {
  const [active, setActive] = useState<Name>(names[0]);
  const [copied, setCopied] = useState(false);
  const id = useId();
  const tabs = useRef<Record<string, HTMLButtonElement | null>>({});
  const bar = useRef<HTMLSpanElement>(null);

  // The bar is placed under the selected tab, and again when the panel's
  // width changes (the fonts load, the window turns).
  useLayoutEffect(() => {
    const place = () => {
      const tab = tabs.current[active];
      if (!tab || !bar.current) return;
      bar.current.style.width = `${tab.offsetWidth}px`;
      bar.current.style.transform = `translateX(${tab.offsetLeft}px)`;
    };
    place();
    const list = tabs.current[active]?.parentElement;
    if (!list) return;
    const observer = new ResizeObserver(place);
    observer.observe(list);
    return () => observer.disconnect();
  }, [active]);

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1600);
    return () => clearTimeout(t);
  }, [copied]);

  // Arrows, Home and End move between the tabs (the WAI-ARIA tabs pattern).
  const keys = (e: KeyboardEvent) => {
    const i = names.indexOf(active);
    const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: names.length - 1 }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    const name = names[(next + names.length) % names.length];
    setActive(name);
    tabs.current[name]?.focus();
  };

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(examples[active]);
      setCopied(true);
    } catch {
      // No clipboard (an insecure page, a refused permission): the text
      // stays there to select by hand.
    }
  };

  return (
    <section className="install-example" aria-label="Install nopacs">
      <div className="example-title"><Terminal size={16} /> Install nopacs</div>
      <div className="install-tabs" role="tablist" aria-label="How to install" onKeyDown={keys}>
        {names.map((name) => (
          <button
            key={name}
            ref={(el) => {
              tabs.current[name] = el;
            }}
            type="button"
            role="tab"
            id={`${id}-${name}`}
            aria-selected={active === name}
            aria-controls={`${id}-panel`}
            tabIndex={active === name ? 0 : -1}
            onClick={() => setActive(name)}
          >
            {name}
          </button>
        ))}
        <span ref={bar} className="install-tab-bar" aria-hidden />
      </div>
      <div className="install-terminal" role="tabpanel" id={`${id}-panel`} aria-labelledby={`${id}-${active}`}>
        <div className="install-terminal-bar">
          <span className="install-dots" aria-hidden><i /><i /><i /></span>
          <span className="install-terminal-name">{active === 'Source' ? 'build from source' : 'run the container'}</span>
          <button type="button" className="install-copy" onClick={copy} aria-label={copied ? 'Copied' : 'Copy the commands'}>
            {copied ? <Check size={14} aria-hidden /> : <Copy size={14} aria-hidden />}
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
        <pre key={active} className="install-lines">
          <code>
            {lines(examples[active]).map((line, i) => (
              <span key={i} className="install-line">
                {line.prompt ? <span className="install-prompt" aria-hidden>$</span> : <span className="install-prompt" aria-hidden />}
                {line.text}
              </span>
            ))}
          </code>
        </pre>
      </div>
      <Link href="/docs/start/install">Installation requirements and binaries <ArrowRight size={14} /></Link>
    </section>
  );
}
