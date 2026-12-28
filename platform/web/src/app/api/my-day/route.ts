import { cookies } from 'next/headers';
import { NextResponse } from 'next/server';

import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { ACCESS_COOKIE } from '@/lib/session';

/** What the reader planned for the days ahead, which the phone keeps (lib/myDay). */
export async function GET() {
  const token = (await cookies()).get(ACCESS_COOKIE)?.value;
  if (!token) return NextResponse.json({ error: 'signed_out' }, { status: 401 });
  try {
    return NextResponse.json(await gatewayJson('/api/v1/my-day', token), { headers: { 'Cache-Control': 'no-store' } });
  } catch (error) {
    return NextResponse.json({ error: 'unavailable' }, { status: error instanceof GatewayHttpError ? error.status : 503 });
  }
}
