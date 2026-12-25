/**
 * This phone's notifications (docs/migration/202-phone-notifications.md):
 * its own address with Apple or Google is given to the gateway, which sends
 * to it directly; no third service is in between. The words, the quiet hours
 * and which kinds arrive are the person's settings, kept by the gateway and
 * the same as the web's.
 */
import * as Notifications from 'expo-notifications';
import * as SecureStore from 'expo-secure-store';
import { Platform } from 'react-native';

import type { EdifyApi } from '../api/edifyApi';

export type PhoneState = 'on' | 'off' | 'blocked' | 'unavailable';

export const PHONE_WORDS: Readonly<Record<PhoneState, { button: string; line: string }>> = {
  on: { button: 'Turn off', line: 'On for this phone. You are told here even when Edify is closed.' },
  off: { button: 'Turn on', line: 'Off for this phone. Turn on to be told here even when Edify is closed.' },
  blocked: { button: 'Open phone settings', line: 'Blocked in the phone’s settings. Allow notifications for Edify there.' },
  unavailable: { button: '', line: 'Phone notifications are not set up on this server yet. The bell still holds every one.' },
};

interface Config {
  /** Whether the server holds the keys for each kind of phone. */
  readonly apps: { readonly android: boolean; readonly ios: boolean };
  readonly unread: readonly string[];
  readonly count: number;
}

/** What is kept on the phone: who turned it on, its address, and when it was last asked about. */
const KEPT = 'edify.push';
const WEEK = 7 * 86_400_000;

interface Kept {
  readonly on?: string;
  readonly token?: string;
  readonly later?: number;
}

export function keptFrom(raw: string | null): Kept {
  try {
    const value: unknown = JSON.parse(raw ?? '{}');
    return typeof value === 'object' && value !== null ? (value as Kept) : {};
  } catch {
    return {};
  }
}

const kept = async () => keptFrom(await SecureStore.getItemAsync(KEPT).catch(() => null));
const keep = async (change: Kept) => SecureStore.setItemAsync(KEPT, JSON.stringify({ ...(await kept()), ...change })).catch(() => undefined);

/** Whether the offer to turn notifications on is due again: "Remind me later" is a week. */
export function offerDue(held: Kept, now: number): boolean {
  return now - (held.later ?? 0) > WEEK;
}

const config = (api: EdifyApi) => api.json<Config>('GET', '/api/v1/notifications/push/config');
const isSetUp = ({ apps }: Config) => (Platform.OS === 'ios' ? apps.ios : apps.android);

/**
 * Android asks each app to name its channels, and a channel's sound and
 * vibration are fixed once made: one for each pair of the person's choices
 * (channelFor, internal/pushdelivery/shape.go).
 */
export const CHANNELS: readonly { readonly id: string; readonly name: string; readonly sound: boolean; readonly vibrate: boolean }[] = [
  { id: 'edify', name: 'Edify', sound: true, vibrate: true },
  { id: 'edify-silent', name: 'Edify, no sound', sound: false, vibrate: true },
  { id: 'edify-still', name: 'Edify, no vibration', sound: true, vibrate: false },
  { id: 'edify-silent-still', name: 'Edify, no sound or vibration', sound: false, vibrate: false },
];

async function makeChannels(): Promise<void> {
  if (Platform.OS !== 'android') return;
  for (const channel of CHANNELS) {
    await Notifications.setNotificationChannelAsync(channel.id, {
      name: channel.name,
      importance: Notifications.AndroidImportance.HIGH,
      // The server already leaves private words out; the lock screen follows the phone's own setting.
      lockscreenVisibility: Notifications.AndroidNotificationVisibility.PRIVATE,
      sound: channel.sound ? 'default' : null,
      enableVibrate: channel.vibrate,
      showBadge: true,
    });
  }
}

/** While the app is in front the banner still shows: the app has no bell count of its own to move. */
export function showWhileOpen(): void {
  Notifications.setNotificationHandler({
    handleNotification: async () => ({ shouldShowBanner: true, shouldShowList: true, shouldPlaySound: false, shouldSetBadge: true }),
  });
}

export async function phoneState(api: EdifyApi, userId: string): Promise<PhoneState> {
  if (!isSetUp(await config(api))) return 'unavailable';
  const permission = await Notifications.getPermissionsAsync();
  if (!permission.granted) return permission.canAskAgain ? 'off' : 'blocked';
  return (await kept()).on === userId ? 'on' : 'off';
}

async function register(api: EdifyApi, userId: string, token: string, asked = false): Promise<void> {
  const before = (await kept()).token;
  if (before && before !== token) {
    // The phone was given a new address: the old one is dead.
    await api.json('POST', '/api/v1/notifications/push/unsubscribe', { endpoint: before, reason: 'replaced' }).catch(() => undefined);
  }
  await api.json('POST', '/api/v1/notifications/push/app', { token, platform: Platform.OS, model: modelOf(), asked });
  await keep({ on: userId, token });
}

function modelOf(): string {
  const constants = Platform.constants as { Model?: string; Brand?: string; systemName?: string };
  return [constants.Brand, constants.Model].filter(Boolean).join(' ') || constants.systemName || Platform.OS;
}

/** Asks the person and gives the gateway this phone's address. */
export async function turnOn(api: EdifyApi, userId: string): Promise<PhoneState> {
  // Android 13 asks only once a channel exists.
  await makeChannels();
  const permission = await Notifications.requestPermissionsAsync();
  if (!permission.granted) return permission.canAskAgain ? 'off' : 'blocked';
  await register(api, userId, String((await Notifications.getDevicePushTokenAsync()).data), true);
  return 'on';
}

export async function turnOff(api: EdifyApi, reason: 'turned_off' | 'signed_out' = 'turned_off'): Promise<void> {
  const { token } = await kept();
  await keep(reason === 'turned_off' ? { on: '', token: '' } : { token: '' });
  if (token) await api.json('POST', '/api/v1/notifications/push/unsubscribe', { endpoint: token, reason });
}

/** Signing out: the next person on this phone must not be told the last one's work. It never waits long. */
export async function endPhone(api: EdifyApi): Promise<void> {
  const work = Promise.all([
    turnOff(api, 'signed_out'),
    Notifications.dismissAllNotificationsAsync(),
    Notifications.setBadgeCountAsync(0),
  ]).catch(() => undefined);
  await Promise.race([work, new Promise((done) => setTimeout(done, 1500))]);
}

/** On each opening: the phone's address is refreshed, and what was read elsewhere leaves its tray and icon. */
export async function syncPhone(api: EdifyApi, userId: string): Promise<void> {
  const now = await config(api);
  if (!isSetUp(now)) return;
  await Notifications.setBadgeCountAsync(now.count);
  const unread = new Set(now.unread);
  for (const shown of await Notifications.getPresentedNotificationsAsync()) {
    const { id } = pressed(shown.request);
    if (id && !unread.has(id)) await Notifications.dismissNotificationAsync(shown.request.identifier);
  }
  if ((await kept()).on !== userId || !(await Notifications.getPermissionsAsync()).granted) return;
  await makeChannels();
  await register(api, userId, String((await Notifications.getDevicePushTokenAsync()).data));
}

export const offerIsDue = async () => offerDue(await kept(), Date.now());
export const remindLater = () => keep({ later: Date.now() });

const OPEN = /^\/notifications\/([A-Za-z0-9_-]{1,40})\/open(\?together=1)?$/;

/** What a notification carries: Apple hands it over beside the message, Google inside it. */
export function pressed(request: unknown): { id: string; open: string } {
  const at = request as {
    content?: { data?: Record<string, unknown> | null };
    trigger?: { payload?: Record<string, unknown>; remoteMessage?: { data?: Record<string, unknown> } | null } | null;
  };
  const from = [at.content?.data, at.trigger?.payload, at.trigger?.remoteMessage?.data];
  const read = (name: string) => {
    const value = from.map((data) => data?.[name]).find((found) => typeof found === 'string');
    return typeof value === 'string' ? value : '';
  };
  const open = OPEN.test(read('url')) ? read('url') : '';
  return { id: read('id'), open };
}

/** Marks the notification read and says which page it is about. Opening decides nothing: the page does. */
export async function openPressed(api: EdifyApi, request: unknown): Promise<string> {
  const { open } = pressed(request);
  if (!open) return '/notifications';
  const { url } = await api.json<{ url: string }>('POST', `/api/v1${open}`, {});
  return url.startsWith('/') && !url.startsWith('//') ? url : '/notifications';
}
