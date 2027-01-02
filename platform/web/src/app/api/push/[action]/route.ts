import { NextResponse } from 'next/server';
import type { NextRequest } from 'next/server';

import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { isSameOrigin } from '@/lib/routes';
import { ACCESS_COOKIE } from '@/lib/session';

/** What a page may ask about this device's notifications; the gateway answers for the signed-in person only. */
const READS = new Set(['config']);
const SAVES = new Set(['subscribe', 'unsubscribe', 'test']);

type Context = { params: Promise<{ action: string }> };

async function ask(request: NextRequest, action: string, body?: unknown) {
  const token = request.cookies.get(ACCESS_COOKIE)?.value;
  if (!token) return NextResponse.json({ error: 'signed_out' }, { status: 401 });
  try {
    const answer = await gatewayJson(`/api/v1/notifications/push/${action}`, token, body === undefined ? {} : { method: 'POST', body });
    return NextResponse.json(answer, { headers: { 'Cache-Control': 'no-store' } });
  } catch (error) {
    const status = error instanceof GatewayHttpError ? error.status : 503;
    return NextResponse.json({ error: error instanceof GatewayHttpError ? error.message : 'unavailable' }, { status });
  }
}

export async function GET(request: NextRequest, { params }: Context) {
  const { action } = await params;
  return READS.has(action) ? ask(request, action) : NextResponse.json({ error: 'not_found' }, { status: 404 });
}

export async function POST(request: NextRequest, { params }: Context) {
  if (!isSameOrigin(request)) return NextResponse.json({ error: 'forbidden' }, { status: 403 });
  const { action } = await params;
  if (!SAVES.has(action)) return NextResponse.json({ error: 'not_found' }, { status: 404 });
  const sent = ((await request.json().catch(() => null)) ?? {}) as Record<string, unknown>;
  // The device's own name comes from its browser, not from the page.
  return ask(request, action, { ...sent, userAgent: (request.headers.get('user-agent') ?? '').slice(0, 255) });
}
