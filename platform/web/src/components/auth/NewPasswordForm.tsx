'use client';

import { useActionState, useState } from 'react';

import type { PasswordResult } from '@/lib/passwordForm';

import { AUTH_BUTTON, AuthAlert } from './AuthCard';

function Eye({ open }: { open: boolean }) {
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
      <path d="M2.5 12s3.5-6 9.5-6 9.5 6 9.5 6-3.5 6-9.5 6-9.5-6-9.5-6Z" />
      <circle cx="12" cy="12" r="3" />
      {open ? null : <path d="m3 3 18 18" />}
    </svg>
  );
}

function PasswordField({ name, label, shows, placeholder }: { name: string; label: string; shows: string; placeholder: string }) {
  const [shown, setShown] = useState(false);
  return (
    <div>
      <label htmlFor={name} className="mb-2 block text-[0.875rem] font-semibold">{label}</label>
      <div className="relative">
        <input
          id={name}
          name={name}
          type={shown ? 'text' : 'password'}
          autoComplete="new-password"
          minLength={8}
          required
          placeholder={placeholder}
          aria-describedby="password-requirements"
          className="h-[50px] w-full rounded-[10px] border border-[#c7d1d7] bg-[#f8fafb] pl-4 pr-12 text-[0.9375rem] outline-none focus:border-[#0e5da3] focus:ring-4 focus:ring-[rgba(14,93,163,0.18)]"
        />
        <button type="button" aria-label={`${shown ? 'Hide' : 'Show'} ${shows}`} aria-pressed={shown} onClick={() => setShown(!shown)}
          className="absolute inset-y-0 right-0 grid w-12 place-items-center rounded-r-[10px] text-[#4d6170] hover:text-[#0b55a0]">
          <Eye open={shown} />
        </button>
      </div>
    </div>
  );
}

/**
 * A new password typed twice: a reset link's page and the change asked for at
 * first sign-in. The rules are the gateway's; its refusal is shown as it says
 * it, and the button cannot be pressed twice while a save is on its way.
 */
export function NewPasswordForm({ save, submitLabel, rules, token }: {
  save: (state: PasswordResult, form: FormData) => Promise<PasswordResult>;
  submitLabel: string;
  rules: readonly string[];
  token?: string;
}) {
  const [state, action, pending] = useActionState(save, { error: '' });
  return (
    <form action={action} className="mt-8 space-y-6" data-form="new-password">
      {token ? <input type="hidden" name="token" value={token} /> : null}
      <PasswordField name="password" label="New password" shows="new password" placeholder="Create a new password" />
      <PasswordField name="confirm" label="Confirm new password" shows="confirmed password" placeholder="Repeat the new password" />
      <div id="password-requirements" className="text-[0.8125rem] text-[#4d6170]">
        <p className="font-semibold text-[#17232b]">Password requirements</p>
        <ul className="mt-1 list-disc space-y-0.5 pl-5">{rules.map((rule) => <li key={rule}>{rule}</li>)}</ul>
      </div>
      {state.error ? <AuthAlert tone="danger">{state.error}</AuthAlert> : null}
      <button type="submit" disabled={pending} aria-busy={pending} className={AUTH_BUTTON}>{pending ? 'Saving…' : submitLabel}</button>
    </form>
  );
}
