import { create } from '@bufbuild/protobuf';

import type { FetchLike } from '../api/connect';
import { UGANDA, findCountry, home, loadHome, offlineOwner, readCountry, setHome, toHome, webAddress } from '../config/homeCountry';
import { PageDrawerSchema } from '../gen/edify/screens/v1/drawer_pb';
import { inCountry } from '../offline/gpsMath';
import { memoryStore } from '../offline/memoryStore';
import { queuedForm } from '../offline/forms';
import { formatMoney, parseMoney } from '../screens/loans/loanRoutes';
import { parsePoint } from '../screens/route/locationReport';
import { dayClock } from '../screens/route/routeData';

const mockKept = new Map<string, string>();
jest.mock('expo-secure-store', () => ({
  getItemAsync: async (key: string) => mockKept.get(key) ?? null,
  setItemAsync: async (key: string, value: string) => void mockKept.set(key, value),
  deleteItemAsync: async (key: string) => void mockKept.delete(key),
}));

const RWANDA = { code: 'RW', name: 'Rwanda', currency: 'RWF', timeZone: 'Africa/Kigali', bounds: { minLat: -3.1, maxLat: -0.8, minLng: 28.6, maxLng: 31.1 } };

const answering = (status: number, body: unknown): FetchLike => async () =>
  ({ ok: status < 300, status, json: async () => body, headers: { get: () => null } }) as unknown as Awaited<ReturnType<FetchLike>>;

beforeEach(async () => {
  await setHome(null);
});

describe('the person’s country', () => {
  it('is Uganda, unnamed, until the server names one', async () => {
    expect(home()).toBe(UGANDA);
    const sent: Record<string, string>[] = [];
    await toHome(async (url, init) => { sent.push(init.headers); return answering(200, {})(url, init); })('x', { method: 'POST', headers: { A: '1' }, body: '' });
    expect(sent).toEqual([{ A: '1' }]);
    expect(webAddress('https://edify.test')).toBe('https://edify.test');
  });

  it('is asked for by email address and kept for the next launch', async () => {
    const found = await findCountry('https://edify.test', answering(200, { country: RWANDA }), 'A@rw.test');
    if (found.kind !== 'country') throw new Error('no country');
    await setHome(found.country);
    await loadHome();
    expect(home()).toEqual(RWANDA);
    expect(webAddress('https://edify.test')).toBe('https://edify.test/c/RW');
    const sent: Record<string, string>[] = [];
    await toHome(async (url, init) => { sent.push(init.headers); return answering(200, {})(url, init); })('x', { method: 'POST', headers: {}, body: '' });
    expect(sent).toEqual([{ 'X-Edify-Country': 'RW' }]);
  });

  it('is not needed where a copy stands alone, and a refusal is said', async () => {
    expect(await findCountry('https://edify.test', answering(404, null), 'a@b.test')).toEqual({ kind: 'alone' });
    expect(await findCountry('https://edify.test', answering(429, { error: 'Too many attempts.' }), 'a@b.test')).toEqual({ kind: 'refused', message: 'Too many attempts.', isBusy: true });
    expect((await findCountry('https://edify.test', answering(200, { country: { code: 'RW' } }), 'a@b.test')).kind).toBe('refused');
    expect(readCountry({ ...RWANDA, bounds: { ...RWANDA.bounds, minLat: 'x' } })).toBeNull();
  });

  it('gives its money, clock and map', async () => {
    expect(formatMoney(45000)).toBe('UGX 45,000');
    expect(dayClock('2026-11-18T05:02:00Z')).toBe('08:02');
    await setHome(RWANDA);
    expect(formatMoney(45000)).toBe('RWF 45,000');
    expect(parseMoney('RWF 1 500')).toBe(1500n);
    expect(dayClock('2026-11-18T05:02:00Z')).toBe('07:02');
    expect(inCountry(-1.95, 30.06)).toBe(true);
    expect(parsePoint('0.3476', '32.5825')).toBe('That point is not in Rwanda. Check the latitude and longitude.');
  });

  it('keeps each country’s saved work apart, and Uganda’s where it was', async () => {
    expect(offlineOwner('u1')).toBe('u1');
    const store = memoryStore();
    const form = (id: string) => queuedForm({ id, userId: offlineOwner('u1'), path: '/x', drawer: create(PageDrawerSchema, { title: 't' }), values: {}, now: 1 });
    await store.addForm(form('uganda'), []);
    await setHome(RWANDA);
    await store.addForm(form('rwanda'), []);
    expect((await store.dueForms(offlineOwner('u1'), 9e15)).map((f) => f.id)).toEqual(['rwanda']);
    await setHome(null);
    expect((await store.dueForms(offlineOwner('u1'), 9e15)).map((f) => f.id)).toEqual(['uganda']);
  });
});
