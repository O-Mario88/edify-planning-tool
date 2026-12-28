/** The plan kept on the phone: whose it is, when it is read again and when it goes. */
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { MY_DAY_KEY, forgetDay, keepDay, keptDay } from './myDay';

const items = [{ id: 'm1', title: 'Joint visit', starts: '2026-12-29T06:00:00Z', when: 'Tue 29 Dec, 09:00 to 10:00', place: 'Mukono', lines: ['School: Riverbank'] }];
const store = new Map<string, string>();
const ask = vi.fn(async () => new Response(JSON.stringify({ items })));

beforeEach(() => {
  store.clear();
  ask.mockClear();
  vi.stubGlobal('window', { localStorage: { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v), removeItem: (k: string) => void store.delete(k) } });
  vi.stubGlobal('fetch', ask);
});

describe('the plan kept on the phone', () => {
  it('is kept for the Regional Program Lead, and not asked for again at once', async () => {
    await keepDay('u1', 'RegionalProgramLead', 1_000);
    await keepDay('u1', 'RegionalProgramLead', 2_000);
    expect(ask).toHaveBeenCalledTimes(1);
    expect(keptDay()).toEqual({ owner: 'u1', at: 1_000, items });
    await keepDay('u1', 'RegionalProgramLead', 200_000);
    expect(ask).toHaveBeenCalledTimes(2);
  });

  it('goes when somebody else signs in, and at sign-out', async () => {
    await keepDay('u1', 'RegionalProgramLead');
    await keepDay('u2', 'CCEO');
    expect(store.has(MY_DAY_KEY)).toBe(false);
    await keepDay('u1', 'RegionalProgramLead');
    forgetDay();
    expect(keptDay()).toBeNull();
  });

  it('stays as it was when the network cannot answer', async () => {
    await keepDay('u1', 'RegionalProgramLead', 1_000);
    ask.mockRejectedValueOnce(new Error('offline'));
    await keepDay('u1', 'RegionalProgramLead', 900_000);
    expect(keptDay()?.at).toBe(1_000);
  });
});
