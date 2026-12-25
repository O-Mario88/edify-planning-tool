'use client';

import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { useState, useTransition } from 'react';

import { confirmTotpSetupAction, removeTotpAction } from '@/app/(app)/settings/actions';
import { Card } from '@/components/blocks/Card';
import { groupedKey } from '@/lib/settingsPage';

const BUTTON = 'inline-flex h-10 items-center rounded-[var(--radius-control)] px-4 text-[length:var(--edify-text-label-size)] font-semibold disabled:opacity-60';
const PRIMARY = `${BUTTON} bg-[var(--brand-primary)] text-white`;
const SECONDARY = `${BUTTON} border border-[var(--edify-border)] text-[var(--edify-text)] hover:bg-[var(--edify-surface-muted)]`;
const PROBLEM = 'text-[length:var(--edify-text-label-size)] font-medium text-rose-700 dark:text-rose-400';

export function AuthenticatorSetup({ secret, otpauthUri, enrolled }: { secret: string; otpauthUri: string; enrolled: boolean }) {
  const router = useRouter();
  // The key this page opened with: a redraw brings another, and the app
  // already holds this one.
  const [key] = useState({ secret, otpauthUri });
  const [code, setCode] = useState('');
  const [error, setError] = useState('');
  const [removeError, setRemoveError] = useState('');
  const [pending, startTransition] = useTransition();

  const confirm = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setError('');
    startTransition(async () => {
      const answer = await confirmTotpSetupAction({ secret: key.secret, code });
      if (answer.ok) router.push('/settings?notice=app-on');
      else setError(answer.message);
    });
  };
  const remove = () => {
    setRemoveError('');
    startTransition(async () => {
      const answer = await removeTotpAction();
      if (answer.ok) router.push('/settings?notice=app-removed');
      else setRemoveError(answer.message);
    });
  };

  return (
    <>
      <Card label="Set up your authenticator app">
        <ol className="list-decimal space-y-4 pl-5">
          <li>Install <strong>Google Authenticator</strong>, <strong>Microsoft Authenticator</strong> or <strong>Authy</strong> on your phone.</li>
          <li>
            If the app is on this device:
            <p className="my-1"><a href={key.otpauthUri} className="font-bold text-[var(--brand-primary-text)] hover:underline">Add Edify Planning to the app</a></p>
            If it is on another device, add an account by hand with this key:
            <code className="mt-2 block break-words rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface-muted)] px-3 py-2 font-mono text-[length:var(--edify-text-body-size)] font-semibold tracking-wide" data-app-secret>
              {groupedKey(key.secret)}
            </code>
            <p className="mt-1 text-[length:var(--edify-text-label-size)] text-[var(--edify-text-muted)]">Time-based, 6 digits, 30 seconds. Account name: your Edify email.</p>
          </li>
          <li>Type the 6-digit code the app shows now, so we know it is set up.</li>
        </ol>
        <form onSubmit={confirm} className="mt-5 space-y-3" data-form="totp-setup">
          <div>
            <label htmlFor="app-code" className="block text-[length:var(--edify-text-label-size)] font-semibold">Code from the app</label>
            <input
              id="app-code" name="code" type="text" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]*" maxLength={6} required
              value={code} onChange={(event) => setCode(event.target.value)}
              aria-invalid={error ? true : undefined} aria-describedby={error ? 'app-code-error' : undefined}
              className="mt-1 h-10 w-40 rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface)] px-3 font-mono text-[length:var(--edify-text-body-size)] tracking-[0.2em] text-[var(--edify-text)]"
            />
          </div>
          {error ? <p id="app-code-error" role="alert" className={PROBLEM}>{error}</p> : null}
          <div className="flex flex-wrap gap-2">
            <button type="submit" disabled={pending} className={PRIMARY}>Turn on</button>
            <Link href="/settings" className={SECONDARY}>Cancel</Link>
          </div>
        </form>
      </Card>
      {enrolled ? (
        <Card label="Already set up">
          <h2 className="text-[length:var(--edify-text-heading-size)] font-semibold">Already set up</h2>
          <p className="mt-1 text-[var(--edify-text-muted)]">Finishing the steps above replaces the key on this account. To stop using the app and go back to email codes:</p>
          {removeError ? <p role="alert" className={`mt-2 ${PROBLEM}`}>{removeError}</p> : null}
          <button type="button" disabled={pending} onClick={remove} className={`mt-3 ${SECONDARY}`}>Remove the authenticator app</button>
        </Card>
      ) : null}
    </>
  );
}
