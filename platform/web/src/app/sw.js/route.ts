import { workerScript } from '@/lib/offlineFiles';

export const dynamic = 'force-static';

// Never cached: a stale worker keeps a phone on an old build.
export function GET() {
  return new Response(workerScript(), { headers: { 'Content-Type': 'application/javascript; charset=utf-8', 'Cache-Control': 'no-cache', 'Service-Worker-Allowed': '/' } });
}
