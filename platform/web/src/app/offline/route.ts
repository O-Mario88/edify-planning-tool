import { offlineHtml } from '@/lib/offlineFiles';

// Made once, at build: it is the same for everyone (lib/offlinePage).
export const dynamic = 'force-static';

export function GET() {
  return new Response(offlineHtml(), { headers: { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-cache' } });
}
