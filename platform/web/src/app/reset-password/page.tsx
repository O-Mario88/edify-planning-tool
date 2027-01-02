import type { Metadata } from 'next';
import { headers } from 'next/headers';
import Link from 'next/link';

import { AUTH_BUTTON, AuthAlert, AuthCard } from '@/components/auth/AuthCard';
import { NewPasswordForm } from '@/components/auth/NewPasswordForm';
import { SignInService } from '@/gen/edify/identity/v1/sign_in_pb';
import { gatewayClient, messageOf } from '@/lib/gateway';
import { PASSWORD_RULES } from '@/lib/passwordForm';

import { resetPasswordAction } from './actions';

// The link's own secret goes to no other site. It is not "no-referrer": the
// sign-in page that follows would then post its form without saying where it
// came from, and be refused (lib/routes.ts, isSameOrigin).
export const metadata: Metadata = { title: 'Reset password · Edify', referrer: 'same-origin' };

/*
 * The page an emailed reset link opens (auth_views.reset_password_view,
 * pages/auth/reset_password.html). The link is checked without being spent.
 */
export default async function ResetPasswordPage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  const given = (await searchParams).token;
  const token = ((Array.isArray(given) ? given[0] : given) ?? '').trim().slice(0, 512);
  let refusal = '';
  try {
    const answer = token ? await gatewayClient(SignInService, undefined, undefined, (await headers()).get('x-forwarded-for')).checkPasswordReset({ token }) : null;
    if (!answer?.valid) refusal = 'This reset link is invalid or has expired. Request a new link from the sign-in page.';
  } catch (error) {
    refusal = messageOf(error, 'This link could not be checked. Try again shortly.');
  }
  return (
    <AuthCard title="Reset password" lead="Choose a new password for your account.">
      {refusal ? (
        <>
          <AuthAlert tone="danger">{refusal}</AuthAlert>
          <Link href="/login" className={`${AUTH_BUTTON} mt-6`}>Return to sign in</Link>
        </>
      ) : (
        <NewPasswordForm save={resetPasswordAction} submitLabel="Set new password" rules={PASSWORD_RULES} token={token} />
      )}
    </AuthCard>
  );
}
