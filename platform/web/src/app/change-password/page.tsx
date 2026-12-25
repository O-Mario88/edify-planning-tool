import type { Metadata } from 'next';
import { redirect } from 'next/navigation';

import { AuthCard } from '@/components/auth/AuthCard';
import { NewPasswordForm } from '@/components/auth/NewPasswordForm';
import { IdentityService } from '@/gen/edify/identity/v1/identity_pb';
import { asReader } from '@/lib/auth';
import { gatewayClient } from '@/lib/gateway';
import { PASSWORD_RULES } from '@/lib/passwordForm';

import { setOwnPasswordAction } from './actions';

export const metadata: Metadata = { title: 'Set a new password · Edify' };

/*
 * Where an account whose password an administrator chose lands, whatever it
 * asked for (auth_views.force_change_password_view,
 * pages/auth/change_password.html): the gateway answers nothing else until
 * the password is the person's own (lib/auth.asReader).
 */
export default async function ChangePasswordPage() {
  const { session } = await asReader((token) => gatewayClient(IdentityService, token).getSession({}));
  if (!session?.mustChangePassword) redirect('/home');
  return (
    <AuthCard title="Password Change Required" lead="Your administrator set a temporary password. Choose your own before continuing.">
      <NewPasswordForm save={setOwnPasswordAction} submitLabel="Set new password and continue" rules={[...PASSWORD_RULES, 'Not your email address']} />
      <form method="post" action="/auth/sign-out" className="mt-4 text-center">
        <button type="submit" className="text-[0.875rem] font-semibold text-[#0b55a0] hover:underline">Sign out</button>
      </form>
    </AuthCard>
  );
}
