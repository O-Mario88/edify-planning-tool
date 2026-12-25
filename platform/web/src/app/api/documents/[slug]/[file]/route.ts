import { NextResponse } from 'next/server';
import type { NextRequest } from 'next/server';

import { accessToken } from '@/lib/auth';
import { environment } from '@/lib/environment';

interface Context {
  readonly params: Promise<{ readonly slug: string; readonly file: string }>;
}

/** The headers of a document's file that reach the browser. */
const KEPT = ['Content-Type', 'Content-Disposition', 'X-Content-Type-Options'];

/** A Document Library file, or the record that printing one began: the gateway checks the reader each time. */
async function forward(method: 'GET' | 'POST', files: readonly string[], request: NextRequest, { params }: Context) {
  const { slug, file } = await params;
  if (!files.includes(file)) {
    return NextResponse.json({ error: 'Not found.' }, { status: 404 });
  }
  const token = await accessToken().catch(() => '');
  if (!token) {
    return NextResponse.json({ error: 'Sign in first.' }, { status: 401 });
  }
  const headers: Record<string, string> = { Authorization: `Bearer ${token}` };
  const agent = request.headers.get('user-agent');
  if (agent) headers['User-Agent'] = agent;
  const res = await fetch(`${environment().gatewayUrl}/api/v1/documents/${encodeURIComponent(slug)}/${file}`, {
    method,
    headers,
    cache: 'no-store',
  });
  const answer = new Headers({ 'Cache-Control': 'no-store' });
  for (const name of KEPT) {
    const value = res.headers.get(name);
    if (value) answer.set(name, value);
  }
  return new NextResponse(res.body, { status: res.status, headers: answer });
}

export function GET(request: NextRequest, context: Context) {
  return forward('GET', ['preview', 'download'], request, context);
}

export function POST(request: NextRequest, context: Context) {
  return forward('POST', ['print'], request, context);
}
