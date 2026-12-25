'use server';

import { cookies, headers } from 'next/headers';
import { redirect } from 'next/navigation';

import { SignInService } from '@/gen/edify/identity/v1/sign_in_pb';
import { gatewayClient, messageOf } from '@/lib/gateway';
import { typedPasswords } from '@/lib/passwordForm';
import type { PasswordResult } from '@/lib/passwordForm';
import { ACCESS_COOKIE, REFRESH_COOKIE } from '@/lib/session';

/** Spends a reset link: the gateway checks it, applies the policy and ends every session. */
export async function resetPasswordAction(_: PasswordResult, form: FormData): Promise<PasswordResult> {
  const token = form.get('token');
  const { password, confirm } = typedPasswords(form);
  try {
    await gatewayClient(SignInService, undefined, undefined, (await headers()).get('x-forwarded-for')).resetPassword({
      token: typeof token === 'string' ? token.slice(0, 512) : '', password, confirm,
    });
  } catch (error) {
    return { error: messageOf(error, 'Your password could not be set. Please try again.') };
  }
  // The gateway has ended the account's sessions; one held here goes too, or
  // the sign-in page would skip itself.
  const jar = await cookies();
  jar.delete({ name: ACCESS_COOKIE, path: '/' });
  jar.delete({ name: REFRESH_COOKIE, path: '/auth' });
  redirect('/login?notice=password-reset');
}
