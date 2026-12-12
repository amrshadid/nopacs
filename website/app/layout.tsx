import { Archivo, IBM_Plex_Mono, IBM_Plex_Sans } from 'next/font/google';
import type { Metadata, Viewport } from 'next';
import { Provider } from '@/components/provider';
import { siteDescription, siteOrigin, siteUrl } from '@/lib/shared';
import './global.css';
import { PrereleaseBanner } from '@/components/prerelease-banner';

// The faces of shadid.dev and its games: Archivo (with its width axis, for
// the wide headings) and IBM Plex Mono for labels and code. Running text is
// IBM Plex Sans: Archivo is a display face and tires the eye in paragraphs.
const archivo = Archivo({
  subsets: ['latin'],
  axes: ['wdth'],
  variable: '--font-archivo',
});

const plexSans = IBM_Plex_Sans({
  subsets: ['latin'],
  weight: ['400', '500', '600', '700'],
  style: ['normal', 'italic'],
  variable: '--font-plex-sans',
});

const plexMono = IBM_Plex_Mono({
  subsets: ['latin'],
  weight: ['400', '500', '600'],
  variable: '--font-plex-mono',
});

// The picture a link preview shows (1200 by 630, the size Open Graph and X
// expect), made from the logo; every page shares it.
const ogImage = { url: `${siteUrl}/og.png`, width: 1200, height: 630, alt: 'NoPACs: a medical imaging archive in Go' };

export const metadata: Metadata = {
  metadataBase: new URL(siteOrigin),
  title: {
    default: 'NoPACs: a medical imaging archive',
    template: '%s · NoPACs',
  },
  description: siteDescription,
  applicationName: 'NoPACs',
  keywords: [
    'DICOM',
    'medical imaging',
    'imaging archive',
    'PACS',
    'DICOMweb',
    'de-identification',
    'anonymize DICOM',
    'MCP',
    'AI assistant',
    'defacing',
    'Go',
    'Golang',
    'FHIR',
  ],
  authors: [{ name: 'NoPACs contributors', url: 'https://github.com/amrshadid/nopacs' }],
  alternates: { canonical: `${siteUrl}/` },
  openGraph: {
    type: 'website',
    siteName: 'NoPACs',
    url: `${siteUrl}/`,
    title: 'NoPACs: a medical imaging archive',
    description: siteDescription,
    images: [ogImage],
  },
  twitter: {
    card: 'summary_large_image',
    images: [ogImage.url],
    title: 'NoPACs: a medical imaging archive',
    description: siteDescription,
  },
  robots: { index: true, follow: true },
};

export const viewport: Viewport = {
  themeColor: [
    { media: '(prefers-color-scheme: light)', color: '#fafaf7' },
    { media: '(prefers-color-scheme: dark)', color: '#1c1e1d' },
  ],
};

export default function Layout({ children }: LayoutProps<'/'>) {
  return (
    <html lang="en" className={`${archivo.variable} ${plexSans.variable} ${plexMono.variable}`} suppressHydrationWarning>
      <body className="flex flex-col min-h-screen">
        <Provider>
          <PrereleaseBanner />
          {children}
        </Provider>
      </body>
    </html>
  );
}
