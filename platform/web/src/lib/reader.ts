import { IdentityService } from '@/gen/edify/identity/v1/identity_pb';

import { asReader } from './auth';
import { gatewayClient } from './gateway';

/** Who reads the page: their role now, and the name they are greeted by. */
export async function reader(): Promise<{ role: string; first: string }> {
  const { session } = await asReader((token) => gatewayClient(IdentityService, token).getSession({}));
  return { role: session?.activeRole ?? '', first: session?.name.trim().split(/\s+/)[0] ?? '' };
}

export async function firstName(): Promise<string> {
  return (await reader()).first;
}
