import { afterEach, describe, expect, it, vi } from 'vitest';
import { NextRequest } from 'next/server';

vi.mock('@/lib/auth', () => ({ accessToken: async () => 'token' }));
vi.mock('@/lib/environment', () => ({ environment: () => ({ gatewayUrl: 'http://gateway' }) }));

import { GET } from './route';

afterEach(() => vi.unstubAllGlobals());

describe('a file handed on to the gateway', () => {
  it('asks for every ticked payment, not the last one alone', async () => {
    const asked: string[] = [];
    vi.stubGlobal('fetch', async (url: string) => {
      asked.push(url);
      return new Response('a,b');
    });
    await GET(new NextRequest('http://localhost:3000/accounts/batch-payments/?export=advances&scope=selected&activity_ids=a1&activity_ids=a2'));
    const query = new URL(asked[0] ?? '').searchParams;
    expect(query.getAll('activity_ids')).toEqual(['a1', 'a2']);
    expect(query.get('target')).toBe('/accounts/batch-payments');
  });
});
