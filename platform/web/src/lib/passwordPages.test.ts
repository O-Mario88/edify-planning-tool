import { create } from '@bufbuild/protobuf';
import { Code, ConnectError } from '@connectrpc/connect';
import { NextRequest } from 'next/server';
import { describe, expect, it } from 'vitest';

import { ErrorDetailSchema } from '@/gen/edify/common/v1/common_pb';
import { proxy } from '@/proxy';

import { isPasswordOwed } from './gateway';
import { typedPasswords } from './passwordForm';
import { groupedKey, settingsNotice } from './settingsPage';
import { signInNotice } from './signInErrors';

describe('the password pages', () => {
  it('opens a reset link and the offline page without a session, and no other page', () => {
    const to = (path: string) => proxy(new NextRequest(`http://localhost:3000${path}`)).headers.get('location');
    for (const path of ['/reset-password?token=abc', '/offline', '/sw.js', '/field-outbox.js']) expect(to(path), path).toBeNull();
    for (const path of ['/change-password', '/settings/two-step/app', '/offline/x']) expect(to(path), path).toContain('/auth/refresh');
  });

  it('knows a refusal that is owed a new password by its reason', () => {
    const owed = (code: string) =>
      new ConnectError('Set a new password to continue.', Code.FailedPrecondition, undefined, [{ desc: ErrorDetailSchema, value: create(ErrorDetailSchema, { code }) }]);
    expect(isPasswordOwed(owed('PASSWORD_CHANGE_REQUIRED'))).toBe(true);
    expect(isPasswordOwed(owed('INVALID_ARGUMENT'))).toBe(false);
    expect(isPasswordOwed(new Error('no'))).toBe(false);
  });

  it('sends a password as it was typed', () => {
    const form = new FormData();
    form.set('password', ' Aa1!aaaa ');
    expect(typedPasswords(form)).toEqual({ password: ' Aa1!aaaa ', confirm: '' });
  });

  it('says only its own words for a code in the address', () => {
    expect(signInNotice('reset-sent')).toContain('If that account exists');
    expect(signInNotice('constructor')).toBe('');
    expect(settingsNotice('app-on')).toContain('authenticator app');
    expect(settingsNotice('<b>')).toBe('');
  });

  it('groups a key in fours', () => {
    expect(groupedKey('ABCDEFGHIJ')).toBe('ABCD EFGH IJ');
  });
});
