import type { Metadata } from 'next';
import { headers } from 'next/headers';
import Link from 'next/link';

import { AUTH_BUTTON, AuthAlert, AuthCard } from '@/components/auth/AuthCard';
import { NewPasswordForm } from '@/components/auth/NewPasswordForm';
import { SignInService } from '@/gen/edify/identity/v1/sign_in_pb';
import { gatewayClient, messageOf } from '@/lib/gateway';
import { PASSWORD_RULES } from '@/lib/passwordForm';

import { setPasswordAction } from './actions';

// The link's own secret goes to no other site. It is not "no-referrer": the
// sign-in page that follows would then post its form without saying where it
// came from, and be refused (lib/routes.ts, isSameOrigin).
export const metadata: Metadata = { title: 'Choose your password · Edify', referrer: 'same-origin' };

const REFUSALS: Readonly<Record<string, string>> = {
  used: 'This invitation has been used. Sign in with the password you chose, or ask for a reset link there.',
  expired: 'This invitation has expired. Ask your administrator for a new one.',
  revoked: 'This invitation was withdrawn. Ask your administrator for a new one.',
};
const INVALID = 'This invitation link is not right. Open the link from the invitation again, or ask your administrator for a new one.';

/*
 * The page an invitation opens (auth_views.set_password_view): somebody new
 * chooses their own password. The link is checked without being spent.
 */
export default async function SetPasswordPage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  const given = (await searchParams).token;
  const token = ((Array.isArray(given) ? given[0] : given) ?? '').trim().slice(0, 512);
  let refusal = '';
  let name = '';
  let email = '';
  try {
    const answer = token ? await gatewayClient(SignInService, undefined, undefined, (await headers()).get('x-forwarded-for')).checkInvitation({ token }) : null;
    if (answer?.valid) ({ name, email } = answer);
    else refusal = REFUSALS[answer?.reason ?? ''] ?? INVALID;
  } catch (error) {
    refusal = messageOf(error, 'This link could not be checked. Try again shortly.');
  }
  return (
    <AuthCard title="Choose your password" lead={refusal ? 'Your invitation to Edify.' : `Welcome, ${name}. You will sign in as ${email}.`}>
      {refusal ? (
        <>
          <AuthAlert tone="danger">{refusal}</AuthAlert>
          <Link href="/login" className={`${AUTH_BUTTON} mt-6`}>Go to sign in</Link>
        </>
      ) : (
        <NewPasswordForm save={setPasswordAction} submitLabel="Set password" rules={PASSWORD_RULES} token={token} />
      )}
    </AuthCard>
  );
}
