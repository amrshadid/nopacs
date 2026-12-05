// The notice on every page while NoPACs has no release.
import { Banner } from 'fumadocs-ui/components/banner';
import { prerelease } from '@/lib/shared';

export function PrereleaseBanner() {
  if (!prerelease) return null;
  return (
    <Banner height="2.5rem" className="prerelease-banner">
      <span className="hidden xl:inline">
        {prerelease.notice} Not a cleared medical device: send only synthetic or public test data.
      </span>
      <span className="xl:hidden">Early development · not a cleared medical device</span>
    </Banner>
  );
}
