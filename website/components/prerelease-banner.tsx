// The notice on every page while nopacs is in prerelease.
import { Banner } from 'fumadocs-ui/components/banner';
import { prerelease } from '@/lib/shared';

export function PrereleaseBanner() {
  if (!prerelease) return null;
  return (
    <Banner height="2.5rem" className="prerelease-banner">
      <span className="hidden xl:inline">
        {prerelease.notice} For synthetic or public test data. No medical device clearance.
      </span>
      <span className="xl:hidden">Development docs · Use synthetic or public test data</span>
    </Banner>
  );
}
