/**
 * What an installed copy of Edify is, as the existing web's manifest says it
 * (apps/frontend/views/pwa_views.py): the same identity, so a phone that has
 * the app already keeps it, with its notifications.
 */
const BRAND = '#2d4862';
const icon = (name: string, size: number, purpose: 'any' | 'maskable') => ({
  src: `/static/icons/${name}-${size}.png`,
  sizes: `${size}x${size}`,
  type: 'image/png',
  purpose,
});

export const dynamic = 'force-static';

export function GET() {
  return new Response(
    JSON.stringify({
      name: 'Edify Planning & Monitoring',
      short_name: 'Edify',
      description: 'Plan activities, track field work and monitor school performance.',
      id: '/',
      start_url: '/',
      scope: '/',
      display: 'standalone',
      launch_handler: { client_mode: ['focus-existing', 'auto'] },
      orientation: 'any',
      background_color: BRAND,
      theme_color: BRAND,
      icons: [icon('icon', 192, 'any'), icon('icon', 512, 'any'), icon('icon-maskable', 192, 'maskable'), icon('icon-maskable', 512, 'maskable')],
    }),
    { headers: { 'Content-Type': 'application/manifest+json', 'Cache-Control': 'public, max-age=3600' } },
  );
}
