import type { NextRequest } from 'next/server';

import { asReader } from '@/lib/auth';
import { environment } from '@/lib/environment';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { isUnavailable } from '@/lib/gateway';
import { seeOther } from '@/lib/routes';
import { NextResponse } from 'next/server';

/**
 * Where a tap on a notification lands (docs/migration/202): the notice is
 * marked read and the reader goes straight to its record. Signed out, they
 * sign in first and come back here (src/proxy.ts). Opening never approves or
 * changes anything.
 */
export async function GET(request: NextRequest, { params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const together = request.nextUrl.searchParams.get('together') === '1' ? '?together=1' : '';
  let url = '/notifications';
  let gone = false;
  try {
    const opened = await asReader((token) =>
      gatewayJson<{ url: string; gone: boolean }>(`/api/v1/notifications/${encodeURIComponent(id)}/open${together}`, token, { method: 'POST', body: {} }),
    );
    url = opened.url;
    gone = opened.gone;
  } catch (error) {
    // Anything but a redirect to sign in: the notification centre has it.
    if (!(error instanceof GatewayHttpError) && !isUnavailable(error)) throw error;
  }
  // While some pages are still the existing application's, so are their records.
  const existing = environment().existingWebUrl;
  if (existing && !gone && !url.startsWith('/notifications') && !url.startsWith('/settings/notifications')) {
    return NextResponse.redirect(`${existing}${url}`, 303);
  }
  return seeOther(request, url);
}
