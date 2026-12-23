// SPDX-License-Identifier: Apache-2.0

// The notice on every page while nopacs is in prerelease.
import { Banner } from 'fumadocs-ui/components/banner';
import { prerelease } from '@/lib/shared';

export function PrereleaseBanner() {
  if (!prerelease) return null;
  return (
    <Banner height="2.5rem" className="prerelease-banner">
      <span className="hidden xl:inline">
        {prerelease.notice} Not a cleared medical device: send only synthetic or public test data.
      </span>
      <span className="xl:hidden">Pre-release · not a cleared medical device</span>
    </Banner>
  );
}
