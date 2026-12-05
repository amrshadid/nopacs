export const appName = 'NoPACs';
export const docsRoute = '/docs';

export const gitConfig = {
  user: 'amrshadid',
  repo: 'nopacs',
  branch: 'develop',
};

// The path GitHub Pages serves the site under (see next.config.mjs).
export const basePath = process.env.NEXT_PUBLIC_BASE_PATH ?? '';

// Where the site is published, for canonical URLs, the sitemap and link
// previews.
export const siteOrigin = 'https://amrshadid.github.io';
export const siteUrl = `${siteOrigin}${basePath || '/nopacs'}`;
export const siteDescription =
  'NoPACs: a medical imaging archive in Go. It receives DICOM, de-identifies it, routes it to a storage, catalogs it as patient, study and series, keeps it whole, and serves it through an API with keys. Two static binaries, no CGO. Not a cleared medical device.';

// The docs are written for the release being prepared, ahead of it. While
// that is so, every page carries a notice; when the first release is out, set
// prerelease to undefined and the notice goes.
export const prerelease: { notice: string } | undefined = {
  notice: 'NoPACs is in early development and has no release yet. These pages describe the development line.',
};
