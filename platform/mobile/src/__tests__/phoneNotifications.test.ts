import * as Notifications from 'expo-notifications';
import * as SecureStore from 'expo-secure-store';

import type { EdifyApi } from '../api/edifyApi';
import { CHANNELS, endPhone, keptFrom, offerDue, openPressed, phoneState, pressed, syncPhone, turnOn } from '../push/phone';

jest.mock('expo-notifications', () => ({
  AndroidImportance: { HIGH: 6 },
  AndroidNotificationVisibility: { PRIVATE: 2 },
  getPermissionsAsync: jest.fn(async () => ({ granted: true, canAskAgain: true })),
  requestPermissionsAsync: jest.fn(async () => ({ granted: true, canAskAgain: true })),
  getDevicePushTokenAsync: jest.fn(async () => ({ type: 'ios', data: 'a1b2' })),
  setNotificationChannelAsync: jest.fn(async () => null),
  setBadgeCountAsync: jest.fn(async () => true),
  getPresentedNotificationsAsync: jest.fn(async () => []),
  dismissNotificationAsync: jest.fn(async () => undefined),
  dismissAllNotificationsAsync: jest.fn(async () => undefined),
}));
const store = new Map<string, string>();
jest.mock('expo-secure-store', () => ({
  getItemAsync: jest.fn(async (key: string) => mockStore().get(key) ?? null),
  setItemAsync: jest.fn(async (key: string, value: string) => void mockStore().set(key, value)),
}));
function mockStore() {
  return store;
}

function gateway(answers: Record<string, unknown> = {}) {
  const calls: { path: string; body: unknown }[] = [];
  const api = {
    json: async (_method: string, path: string, body: unknown) => {
      calls.push({ path: path.replace('/api/v1/notifications/', ''), body });
      return answers[path.replace('/api/v1/notifications/', '')] ?? { apps: { android: false, ios: true }, unread: [], count: 0 };
    },
  } as unknown as EdifyApi;
  return { api, calls };
}

beforeEach(() => store.clear());

test('a press is read from where Apple and Google each put it', () => {
  const url = '/notifications/cm123/open';
  expect(pressed({ content: { data: null }, trigger: { payload: { id: 'cm123', url } } })).toEqual({ id: 'cm123', open: url });
  expect(pressed({ content: { data: {} }, trigger: { remoteMessage: { data: { id: 'cm123', url } } } })).toEqual({ id: 'cm123', open: url });
  expect(pressed({ content: { data: { id: 'cm123', url: `${url}?together=1` } }, trigger: null }).open).toBe(`${url}?together=1`);
  expect(pressed({ content: { data: { url: 'https://example.com/' } } }).open).toBe('');
});

test('opening marks it read and goes to its record, never off the app', async () => {
  const request = { content: { data: { id: 'n1', url: '/notifications/n1/open' } } };
  const { api, calls } = gateway({ 'n1/open': { url: '/my-plan/abc' } });
  expect(await openPressed(api, request)).toBe('/my-plan/abc');
  expect(calls).toEqual([{ path: 'n1/open', body: {} }]);
  expect(await openPressed(gateway({ 'n1/open': { url: '//evil.example' } }).api, request)).toBe('/notifications');
});

test('a phone is on for the person who turned it on, and signing out ends it', async () => {
  const { api, calls } = gateway();
  expect(await phoneState(api, 'u1')).toBe('off');
  expect(await turnOn(api, 'u1')).toBe('on');
  expect(calls.at(-1)).toMatchObject({ path: 'push/app', body: { token: 'a1b2', platform: 'ios' } });
  expect(await phoneState(api, 'u1')).toBe('on');
  expect(await phoneState(api, 'u2')).toBe('off');
  await endPhone(api);
  expect(calls.at(-1)).toEqual({ path: 'push/unsubscribe', body: { endpoint: 'a1b2', reason: 'signed_out' } });
  expect(Notifications.dismissAllNotificationsAsync).toHaveBeenCalled();
  // Signing in again brings it back for them, not for another person.
  calls.length = 0;
  await syncPhone(api, 'u2');
  expect(calls.map((call) => call.path)).toEqual(['push/config']);
  await syncPhone(api, 'u1');
  expect(calls.at(-1)?.path).toBe('push/app');
});

test('what was read elsewhere leaves the tray, and the icon shows the count', async () => {
  const note = (id: string) => ({ request: { identifier: `shown-${id}`, content: { data: { id } }, trigger: null } });
  jest.mocked(Notifications.getPresentedNotificationsAsync).mockResolvedValueOnce([note('read'), note('unread')] as never);
  await syncPhone(gateway({ 'push/config': { apps: { android: false, ios: true }, unread: ['unread'], count: 4 } }).api, 'u1');
  expect(jest.mocked(Notifications.dismissNotificationAsync).mock.calls).toEqual([['shown-read']]);
  expect(Notifications.setBadgeCountAsync).toHaveBeenLastCalledWith(4);
});

test('a refusal is said, and so is a server with no keys', async () => {
  jest.mocked(Notifications.getPermissionsAsync).mockResolvedValueOnce({ granted: false, canAskAgain: false } as never);
  expect(await phoneState(gateway().api, 'u1')).toBe('blocked');
  expect(await phoneState(gateway({ 'push/config': { apps: { android: true, ios: false }, unread: [], count: 0 } }).api, 'u1')).toBe('unavailable');
});

test('the offer waits a week, and unreadable notes on the phone start afresh', () => {
  const week = 7 * 86_400_000;
  expect(offerDue({}, Date.now())).toBe(true);
  expect(offerDue({ later: 1000 }, 1000 + week)).toBe(false);
  expect(offerDue({ later: 1000 }, 1001 + week)).toBe(true);
  expect(keptFrom('not json')).toEqual({});
  expect(SecureStore.getItemAsync).toBeDefined();
});

test('the channels are the ones the server names', () => {
  expect(CHANNELS.map((channel) => channel.id)).toEqual(['edify', 'edify-silent', 'edify-still', 'edify-silent-still']);
});
