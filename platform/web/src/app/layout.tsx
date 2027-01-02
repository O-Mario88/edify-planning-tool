import type { Metadata, Viewport } from 'next';
import { connection } from 'next/server';
import type { ReactNode } from 'react';

import './globals.css';
import { homeAttribute } from '../lib/home';
import LEGACY_STYLESHEETS from '../styles/generated/legacy-stylesheets.json';

export const metadata: Metadata = {
  title: 'Edify Command Center',
  robots: { index: false, follow: false },
  // Added to a phone's Home Screen, which an iPhone needs before it will
  // show Edify's notifications (src/app/manifest.webmanifest).
  manifest: '/manifest.webmanifest',
  icons: { icon: '/static/icons/icon-192.png', apple: '/static/icons/apple-touch-icon.png' },
  appleWebApp: { capable: true, title: 'Edify', statusBarStyle: 'default' },
};

export const viewport: Viewport = {
  width: 'device-width',
  initialScale: 1,
  viewportFit: 'cover',
  themeColor: '#dbe4eb',
};

/*
 * The saved theme is applied before the page paints, as the existing web's
 * base.html does, from the same per-browser key ("edify_theme": light, dark
 * or system). It is a viewer's preference, not data.
 */
const THEME_SCRIPT = `(function(){try{var p=localStorage.getItem('edify_theme')||'light';
var d=p==='dark'||(p==='system'&&matchMedia('(prefers-color-scheme: dark)').matches);
var h=document.documentElement;h.classList.remove('light','theme-dark','dark');
h.classList.add(d?'theme-dark':'light');if(d)h.classList.add('dark');h.dataset.theme=d?'dark':'light';}catch(e){}})();`;

export default async function RootLayout({ children }: { children: ReactNode }) {
  // One build serves every country, so no page is drawn before the copy that
  // serves it knows which country it is.
  await connection();
  return (
    <html lang="en" className="light h-full" data-country={homeAttribute()} suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_SCRIPT }} />
        {/* The existing web's own stylesheets, in its order (templates/base.html;
            copied by scripts/sync-tokens.mjs), so a page is drawn as it is there. */}
        {LEGACY_STYLESHEETS.map((href) => (
          <link key={href} rel="stylesheet" href={href} precedence="edify-legacy" />
        ))}
      </head>
      <body className="h-full bg-[var(--edify-bg)] text-[var(--edify-text)] antialiased">{children}</body>
    </html>
  );
}
