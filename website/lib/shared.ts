export const appName = 'NoPACs';
export const docsRoute = '/docs';

export const gitConfig = {
  user: 'amrshadid',
  repo: 'nopacs',
  branch: 'develop',
};

// A path prefix for the site, empty at nopacs.shadid.dev (see next.config.mjs).
export const basePath = process.env.NEXT_PUBLIC_BASE_PATH ?? '';

// Where the site is published, for canonical URLs, the sitemap and link
// previews.
export const siteOrigin = 'https://nopacs.shadid.dev';
export const siteUrl = `${siteOrigin}${basePath}`;
export const siteDescription =
  'NoPACs: a medical imaging archive in Go. It receives DICOM, de-identifies it, routes it to a storage, catalogs it as patient, study and series, keeps it whole, and serves it through an API with keys, and to AI assistants over MCP with masked keys. Two static binaries, no CGO. Not a cleared medical device.';

// The docs are written for the release being prepared, ahead of it. While
// that is so, every page carries a notice; when the first release is out, set
// prerelease to undefined and the notice goes.
export const prerelease: { notice: string } | undefined = {
  notice: 'NoPACs is in pre-release (v0.1.0-rc.1, for trying it). These pages describe the development line, ahead of the next release.',
};
