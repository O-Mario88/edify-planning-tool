import { Code, ConnectError } from '@connectrpc/connect';
import type { NextRequest } from 'next/server';

import { SignInService } from '@/gen/edify/identity/v1/sign_in_pb';
import { gatewayClient } from '@/lib/gateway';
import { formFields, isSameOrigin, seeOther } from '@/lib/routes';

/** Asks for a reset link. The answer never says whether the address has an account. */
export async function POST(request: NextRequest) {
  if (!isSameOrigin(request)) return seeOther(request, '/login?error=forbidden');
  const { email = '' } = await formFields(request, ['email']);
  if (!email.trim()) return seeOther(request, '/login?step=forgot');
  try {
    const client = gatewayClient(SignInService, undefined, request.headers.get('user-agent') ?? undefined, request.headers.get('x-forwarded-for'));
    await client.requestPasswordReset({ email: email.trim().toLowerCase() });
    return seeOther(request, '/login?notice=reset-sent');
  } catch (error) {
    const throttled = error instanceof ConnectError && error.code === Code.ResourceExhausted;
    return seeOther(request, `/login?step=forgot&error=${throttled ? 'throttled' : 'reset'}`);
  }
}
