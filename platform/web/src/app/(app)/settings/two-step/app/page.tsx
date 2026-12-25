import type { Metadata } from 'next';

import { AuthenticatorSetup } from '@/components/settings/AuthenticatorSetup';
import { Card } from '@/components/blocks/Card';
import { SettingsScreenService } from '@/gen/edify/screens/v1/settings_pb';
import { beginTotpSetupAction } from '@/app/(app)/settings/actions';
import { asReader } from '@/lib/auth';
import { gatewayClient } from '@/lib/gateway';

export const metadata: Metadata = { title: 'Authenticator app · Edify' };

/*
 * Enrols an authenticator app (auth_views.mfa_app_setup_view,
 * pages/settings/two_step_app.html): a fresh key on every visit, active once
 * the person types the code their app shows for it.
 */
export default async function AuthenticatorAppPage() {
  const [setup, settings] = await Promise.all([
    beginTotpSetupAction(),
    asReader((token) => gatewayClient(SettingsScreenService, token).getSettings({})),
  ]);
  return (
    <div className="mx-auto max-w-[720px] space-y-5 px-4 pb-24 pt-5 sm:px-6 lg:pb-8" data-page="/settings/two-step/app">
      <div data-block="header">
        <h1 className="text-[length:var(--edify-text-display-size)] font-bold leading-[1.15] text-[var(--edify-text)]">Set up your authenticator app</h1>
        <p className="text-[length:var(--edify-text-label-size)] font-medium text-[var(--edify-text-muted)]">
          Codes come from an app on your phone, so this works even when email or text messages cannot reach you.
        </p>
      </div>
      {setup.ok && setup.secret ? (
        <AuthenticatorSetup secret={setup.secret} otpauthUri={setup.otpauthUri ?? ''} enrolled={settings.twoStep?.appAvailable ?? false} />
      ) : (
        <Card label="Authenticator app"><p role="alert">{setup.message || 'Could not start authenticator app setup.'}</p></Card>
      )}
    </div>
  );
}
