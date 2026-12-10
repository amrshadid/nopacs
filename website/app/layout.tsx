import { GeistSans } from 'geist/font/sans';
import { GeistMono } from 'geist/font/mono';
import type { Metadata, Viewport } from 'next';
import { Provider } from '@/components/provider';
import { siteDescription, siteOrigin, siteUrl } from '@/lib/shared';
import './global.css';
import { PrereleaseBanner } from '@/components/prerelease-banner';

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
    { media: '(prefers-color-scheme: light)', color: '#ffffff' },
    { media: '(prefers-color-scheme: dark)', color: '#101a2b' },
  ],
};

export default function Layout({ children }: LayoutProps<'/'>) {
  return (
    <html lang="en" className={`${GeistSans.variable} ${GeistMono.variable}`} suppressHydrationWarning>
      <body className="flex flex-col min-h-screen">
        <Provider>
          <PrereleaseBanner />
          {children}
        </Provider>
      </body>
    </html>
  );
}
