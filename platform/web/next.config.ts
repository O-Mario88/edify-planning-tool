import type { NextConfig } from 'next';

import { loadEnvironment } from './src/lib/environment';

// Refuse to build or start against anything but a development or staging
// gateway (src/lib/environment.ts), as the app does.
loadEnvironment(process.env);

const securityHeaders = [
  { key: 'X-Frame-Options', value: 'DENY' },
  { key: 'X-Content-Type-Options', value: 'nosniff' },
  { key: 'Referrer-Policy', value: 'same-origin' },
  { key: 'Permissions-Policy', value: 'camera=(), microphone=(), geolocation=(self)' },
];

const config: NextConfig = {
  poweredByHeader: false,
  reactStrictMode: true,
  // A Document Library file may be 40 MB (the gateway's own limit); the proxy
  // otherwise cuts a request's body at 10 MB.
  experimental: {
    proxyClientMaxBodySize: '42mb',
    // A page loaded ahead (LoadAhead.tsx) is used for this many seconds; a
    // page that was opened is asked for again each time.
    staleTimes: { dynamic: 0, static: 30 },
  },
  async headers() {
    return [
      { source: '/:path*', headers: securityHeaders },
      // A document's PDF is shown inside its own page, and nowhere else.
      { source: '/api/documents/:slug/preview', headers: [{ key: 'X-Frame-Options', value: 'SAMEORIGIN' }] },
    ];
  },
  async rewrites() {
    return [{ source: '/documents/:slug/download', destination: '/api/documents/:slug/download' }];
  },
};

export default config;
