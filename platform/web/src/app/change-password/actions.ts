'use server';

import { redirect } from 'next/navigation';

import { AccountService } from '@/gen/edify/identity/v1/accounts_pb';
import { asReader } from '@/lib/auth';
import { gatewayClient, isUnauthenticated, messageOf } from '@/lib/gateway';
import { typedPasswords } from '@/lib/passwordForm';
import type { PasswordResult } from '@/lib/passwordForm';

/** Replaces the password an administrator chose; the reader stays signed in. */
export async function setOwnPasswordAction(_: PasswordResult, form: FormData): Promise<PasswordResult> {
  const answer = await asReader(async (token): Promise<PasswordResult> => {
    try {
      await gatewayClient(AccountService, token).setNewPassword(typedPasswords(form));
      return { error: '' };
    } catch (error) {
      if (isUnauthenticated(error)) throw error;
      return { error: messageOf(error, 'Your password could not be set. Please try again.') };
    }
  });
  if (answer.error) return answer;
  redirect('/home');
}
