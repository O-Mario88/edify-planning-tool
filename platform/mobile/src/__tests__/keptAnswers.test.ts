import { create } from '@bufbuild/protobuf';

import { ApiError } from '../api/connect';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import type { GetPageResponse } from '../gen/edify/screens/v1/page_screen_pb';
import { KEPT_AT_MOST, KEPT_FOR_MS, KeptAnswers, asOf, keptFirst, pageName } from '../offline/keptAnswers';
import { memoryStore } from '../offline/memoryStore';

const page = (webPath: string) => create(GetPageResponseSchema, { webPath });
const settle = () => new Promise((done) => setTimeout(done, 0));
const NAME = pageName('/my-plan', {});

function screen() {
  const shown: [string, number][] = [];
  return { shown, show: (answer: GetPageResponse, at: number) => void shown.push([answer.webPath, at]) };
}

describe('what the phone keeps of a page', () => {
  it('names a page by what was asked, and never one with money, decisions or messages', () => {
    expect(pageName('/my-plan/', { tab: 'week', fy: '' })).toBe('page:/my-plan?tab=week');
    expect(pageName('/schools', { b: '2', a: '1' })).toBe(pageName('/schools/', { a: '1', b: '2' }));
    for (const path of ['/accounts/payments', '/fund-requests/weekly', '/priorities/approvals', '/messages', '/users', '/schoolsx']) expect(pageName(path, {})).toBe('');
    expect(pageName('/my-plan', { export: 'xlsx' })).toBe('');
  });

  it('shows the last answer at once, then the new one', async () => {
    const kept = new KeptAnswers(memoryStore(), 'edwin', 'CCEO', () => 5000);
    await kept.write(NAME, GetPageResponseSchema, page('old'));
    const { shown, show } = screen();
    let answer: (page: GetPageResponse) => void = () => undefined;
    const asking = keptFirst(kept, NAME, GetPageResponseSchema, () => new Promise((done) => { answer = done; }), show);
    await settle();
    expect(shown).toEqual([['old', 5000]]);
    answer(page('new'));
    await asking;
    expect(shown).toEqual([['old', 5000], ['new', 0]]);
    expect((await kept.read(NAME, GetPageResponseSchema))?.answer.webPath).toBe('new');
  });

  it('never puts the old answer over the new one', async () => {
    const store = memoryStore();
    await new KeptAnswers(store, 'edwin', 'CCEO').write(NAME, GetPageResponseSchema, page('old'));
    const slow = { ...store, keptAnswer: async (...asked: Parameters<typeof store.keptAnswer>) => { await settle(); await settle(); return store.keptAnswer(...asked); } };
    const { shown, show } = screen();
    await keptFirst(new KeptAnswers(slow, 'edwin', 'CCEO'), NAME, GetPageResponseSchema, async () => page('new'), show);
    await settle(); await settle(); await settle();
    expect(shown).toEqual([['new', 0]]);
  });

  it('is nobody else’s, no other role’s and no other country’s', async () => {
    const store = memoryStore();
    await new KeptAnswers(store, 'u1', 'CCEO').write(NAME, GetPageResponseSchema, page('mine'));
    // Rwanda's accounts are kept as "RW:<id>" (offlineOwner), so the same id there is another owner.
    for (const [owner, capacity] of [['u2', 'CCEO'], ['u1', 'Program Lead'], ['u1', 'CCEO:acting'], ['RW:u1', 'CCEO']] as const) {
      expect(await new KeptAnswers(store, owner, capacity).read(NAME, GetPageResponseSchema)).toBeNull();
    }
    await store.forgetOthers('u2');
    expect(await new KeptAnswers(store, 'u1', 'CCEO').read(NAME, GetPageResponseSchema)).toBeNull();
  });

  it('goes at sign-out, after three days, and when the clock was turned back', async () => {
    const store = memoryStore();
    let now = 1_000_000;
    const kept = new KeptAnswers(store, 'u1', 'CCEO', () => now);
    await kept.write(NAME, GetPageResponseSchema, page('mine'));
    now += KEPT_FOR_MS;
    expect(await kept.read(NAME, GetPageResponseSchema)).not.toBeNull();
    now += 1;
    expect(await kept.read(NAME, GetPageResponseSchema)).toBeNull();
    now = 10;
    expect(await kept.read(NAME, GetPageResponseSchema)).toBeNull();
    now = 1_000_000;
    await store.forgetAnswers();
    expect(await kept.read(NAME, GetPageResponseSchema)).toBeNull();
  });

  it('is taken off the phone and the screen when the server refuses the page', async () => {
    const kept = new KeptAnswers(memoryStore(), 'u1', 'CCEO');
    await kept.write(NAME, GetPageResponseSchema, page('mine'));
    const refused = jest.fn();
    const asking = keptFirst(kept, NAME, GetPageResponseSchema, async () => { await settle(); throw new ApiError('Not yours', 'permission_denied', '', ''); }, () => undefined, { refused });
    await expect(asking).rejects.toThrow('Not yours');
    expect(refused).toHaveBeenCalled();
    expect(await kept.read(NAME, GetPageResponseSchema)).toBeNull();
  });

  it('stays through a lost connection', async () => {
    const kept = new KeptAnswers(memoryStore(), 'u1', 'CCEO', () => 7);
    await kept.write(NAME, GetPageResponseSchema, page('mine'));
    const { shown, show } = screen();
    const asking = keptFirst(kept, NAME, GetPageResponseSchema, async () => { await settle(); throw new ApiError('Offline', 'network', '', ''); }, show);
    await expect(asking).rejects.toThrow('Offline');
    expect(shown).toEqual([['mine', 7]]);
    expect(await kept.read(NAME, GetPageResponseSchema)).not.toBeNull();
  });

  it('is read ahead only when it is not new', async () => {
    let now = 0;
    const kept = new KeptAnswers(memoryStore(), 'u1', 'CCEO', () => now);
    const ask = jest.fn(async () => page('ahead'));
    for (const at of [0, 99, 100]) {
      now = at;
      await kept.ahead(NAME, GetPageResponseSchema, ask, 100, () => true);
    }
    expect(ask).toHaveBeenCalledTimes(2);
  });

  it('keeps only the newest', async () => {
    const store = memoryStore();
    let now = 1;
    const kept = new KeptAnswers(store, 'u1', 'CCEO', () => now++);
    for (let i = 0; i <= KEPT_AT_MOST; i++) await kept.write(`page:${i}`, GetPageResponseSchema, page(String(i)));
    expect(await store.keptAnswer('u1', 'CCEO', 'page:0')).toBeNull();
    expect(await store.keptAnswer('u1', 'CCEO', 'page:1')).not.toBeNull();
  });

  it('says how old it is', () => {
    const now = new Date(2026, 11, 26, 9, 30);
    expect(asOf(new Date(2026, 11, 26, 8, 5).getTime(), now)).toBe('08:05');
    expect(asOf(new Date(2026, 11, 25, 23, 5).getTime(), now)).toBe('yesterday 23:05');
    expect(asOf(new Date(2026, 11, 24, 14, 0).getTime(), now)).toBe('24 Dec 14:00');
  });
});
