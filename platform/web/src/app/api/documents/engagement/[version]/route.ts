import { NextResponse } from 'next/server';

import { accessToken } from '@/lib/auth';
import { environment } from '@/lib/environment';

/** A reading heartbeat: the page and the seconds read since the last. The gateway bounds what it credits. */
export async function POST(request: Request, { params }: { readonly params: Promise<{ readonly version: string }> }) {
  const token = await accessToken().catch(() => '');
  if (!token) {
    return NextResponse.json({ error: 'Sign in first.' }, { status: 401 });
  }
  const { version } = await params;
  const res = await fetch(`${environment().gatewayUrl}/api/v1/document-engagement/${encodeURIComponent(version)}`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: await request.text(),
    cache: 'no-store',
  });
  return new NextResponse(await res.text(), {
    status: res.status,
    headers: { 'Content-Type': res.headers.get('Content-Type') || 'application/json', 'Cache-Control': 'no-store' },
  });
}
