import { cookies } from 'next/headers';
import { NextResponse } from 'next/server';
import type { NextRequest } from 'next/server';

import { environment } from '@/lib/environment';
import { isSameOrigin } from '@/lib/routes';
import { ACCESS_COOKIE } from '@/lib/session';

/**
 * Adding countries, from the browser: the list and how far each new one has
 * come, a file of places read, a country asked for, and what is done with one
 * (open, pause, resume, retry, invite). The gateway decides who may.
 */
const ACTION = /^[A-Z]{2}\/(open|pause|resume|retry|invite)$/;

async function ask(target: string, init: RequestInit): Promise<NextResponse> {
  const token = (await cookies()).get(ACCESS_COOKIE)?.value;
  if (!token) return NextResponse.json({ error: 'Your session has ended. Reload the page to sign in again.' }, { status: 401 });
  let answer: Response;
  try {
    answer = await fetch(environment().gatewayUrl + target, { ...init, headers: { ...init.headers, Authorization: `Bearer ${token}` }, cache: 'no-store' });
  } catch {
    return NextResponse.json({ error: 'The platform could not be reached. Try again in a moment.' }, { status: 502 });
  }
  return new NextResponse(await answer.text(), { status: answer.status, headers: { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' } });
}

type Context = { params: Promise<{ path?: string[] }> };

export async function GET(_: NextRequest, context: Context) {
  if ((await context.params).path) return NextResponse.json({ error: 'not_found' }, { status: 404 });
  return ask('/api/v1/onboarding', {});
}

export async function POST(request: NextRequest, context: Context) {
  if (!isSameOrigin(request)) return NextResponse.json({ error: 'forbidden' }, { status: 403 });
  const path = ((await context.params).path ?? []).join('/');
  const body = await request.arrayBuffer();
  if (path === 'places') return ask(`/api/v1/onboarding-places${request.nextUrl.search}`, { method: 'POST', body, headers: { 'Content-Type': 'application/octet-stream' } });
  if (path !== '' && !ACTION.test(path)) return NextResponse.json({ error: 'not_found' }, { status: 404 });
  return ask(`/api/v1/onboarding${path ? `/${path}` : ''}`, { method: 'POST', body, headers: { 'Content-Type': 'application/json' } });
}
