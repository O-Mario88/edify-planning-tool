import { Code, ConnectError } from '@connectrpc/connect';
import { NextResponse } from 'next/server';
import type { NextRequest } from 'next/server';

import { IdentityService } from '@/gen/edify/identity/v1/identity_pb';
import { PageDrawerService } from '@/gen/edify/screens/v1/drawer_pb';
import { isDrawerPath } from '@/lib/drawerLogic';
import { gatewayClient } from '@/lib/gateway';
import { isSameOrigin } from '@/lib/routes';
import { ACCESS_COOKIE } from '@/lib/session';

/** What the gateway decided against: kept on the phone with its reason. Anything else is tried again. */
const DECIDED = new Set([Code.InvalidArgument, Code.FailedPrecondition, Code.PermissionDenied, Code.NotFound, Code.AlreadyExists]);

const refused = (error: string) => NextResponse.json({ error }, { status: 422 });

/**
 * Sends one action the field outbox kept (public/field-outbox.js), as the
 * drawer would have. 401 is a session to renew, 422 a refusal to show, and
 * anything else means try again later.
 */
export async function POST(request: NextRequest) {
  if (!isSameOrigin(request)) return NextResponse.json({ error: 'forbidden' }, { status: 403 });
  const token = request.cookies.get(ACCESS_COOKIE)?.value;
  if (!token) return NextResponse.json({ error: 'signed_out' }, { status: 401 });
  const kept = (await request.json().catch(() => null)) as { owner?: unknown; path?: unknown; values?: unknown } | null;
  if (!kept || typeof kept.path !== 'string' || !isDrawerPath(kept.path) || typeof kept.values !== 'object' || kept.values === null) {
    return refused('This saved action cannot be read. Enter it again.');
  }
  const values = Object.fromEntries(Object.entries(kept.values).map(([name, value]) => [name, String(value)]));
  try {
    // The page's word for whose this is may be old: another person can have
    // signed in on this phone in another tab.
    const { session } = await gatewayClient(IdentityService, token).getSession({});
    if (session?.userId !== kept.owner) return NextResponse.json({ error: 'other_account' }, { status: 409 });
    const answer = await gatewayClient(PageDrawerService, token).saveDrawer({ path: kept.path, values });
    return answer.saved ? NextResponse.json({ saved: true, message: answer.message }) : refused(answer.error || 'This could not be saved. Open the activity and check it.');
  } catch (error) {
    if (!(error instanceof ConnectError)) return NextResponse.json({ error: 'unavailable' }, { status: 503 });
    if (error.code === Code.Unauthenticated) return NextResponse.json({ error: 'signed_out' }, { status: 401 });
    return DECIDED.has(error.code) ? refused(error.rawMessage) : NextResponse.json({ error: 'unavailable' }, { status: 503 });
  }
}
