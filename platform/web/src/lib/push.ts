/**
 * This device's side of phone and computer notifications
 * (docs/migration/202-phone-notifications.md), as the existing web's
 * static/js/push-notifications.js has it: turning them on and off, saying in
 * words why a device cannot have them, keeping the server's copy of the
 * device current, and clearing from the tray what was read somewhere else.
 * The service worker (src/lib/serviceWorker.ts) shows them.
 */
export type PushState = 'on' | 'off' | 'blocked' | 'install' | 'unsupported' | 'unavailable' | 'offline';

export type PushConfig = { enabled: boolean; key: string; devices: number; unread: string[]; count: number };

/** What the control says, by state: its button, and the sentence beside it. */
export const PUSH_WORDS: Readonly<Record<PushState, { button: string; line: string }>> = {
  on: { button: 'Turn off on this device', line: 'On for this device. You are told here even when Edify is closed.' },
  off: { button: 'Turn on notifications', line: 'Off for this device. Turn on to be told here even when Edify is closed.' },
  blocked: { button: '', line: 'Blocked on this device. Allow notifications for Edify in the browser or device settings, then come back.' },
  install: { button: '', line: 'On an iPhone or iPad, add Edify to the Home Screen first: tap Share, then Add to Home Screen, and open Edify from there.' },
  unsupported: { button: '', line: 'This browser cannot show notifications. The bell still holds every one.' },
  unavailable: { button: '', line: 'Notifications outside the app are not set up on this server yet. The bell still holds every one.' },
  offline: { button: 'Try again', line: 'Notifications could not be checked just now. Try again when you are back online.' },
};

/** Set, by person, while they have this device turned on. */
const ON_KEY = 'edify-push-on';
const SYNCED_KEY = 'edify-push-synced';
const DAY = 86_400_000;
/** Who is signed in on this page (sync says). */
let person = '';

/** Tells every control on the page that this device's state moved. */
export const PUSH_CHANGED = 'edify:push-changed';

const kept = {
  get(key: string): string {
    try {
      return window.localStorage.getItem(key) ?? '';
    } catch {
      return ''; // private browsing
    }
  },
  set(key: string, value: string | null) {
    try {
      if (value === null) window.localStorage.removeItem(key);
      else window.localStorage.setItem(key, value);
    } catch {
      // Nothing can be kept: the device is asked again next time.
    }
  },
};

export function isApple(agent: string, platform: string, touches: number): boolean {
  return /iPhone|iPad|iPod/.test(agent) || (platform === 'MacIntel' && touches > 1);
}

/** An iPhone or iPad shows a website's notifications only once it is on the Home Screen. */
export function needsHomeScreen(): boolean {
  const installed = window.matchMedia('(display-mode: standalone)').matches || (navigator as { standalone?: boolean }).standalone === true;
  return isApple(navigator.userAgent, navigator.platform, navigator.maxTouchPoints) && !installed;
}

const supported = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;

async function call<T>(action: string, body?: object, keepalive = false): Promise<T> {
  const response = await fetch(`/api/push/${action}`, {
    method: body ? 'POST' : 'GET',
    credentials: 'same-origin',
    keepalive,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  const answer = (await response.json().catch(() => ({}))) as T & { error?: string };
  if (!response.ok) throw new Error(answer.error || `push ${response.status}`);
  return answer;
}

export const pushConfig = () => call<PushConfig>('config');
export const sendTest = () => call<{ devices: number }>('test', {});

export function keyBytes(key: string): Uint8Array<ArrayBuffer> {
  const text = atob((key + '==='.slice(0, (4 - (key.length % 4)) % 4)).replace(/-/g, '+').replace(/_/g, '/'));
  const bytes = new Uint8Array(new ArrayBuffer(text.length));
  for (let i = 0; i < text.length; i += 1) bytes[i] = text.charCodeAt(i);
  return bytes;
}

async function subscription(): Promise<PushSubscription | null> {
  if (!supported()) return null;
  return (await navigator.serviceWorker.ready).pushManager.getSubscription();
}

export async function pushState(): Promise<PushState> {
  if (needsHomeScreen()) {
    const set = await pushConfig().then((config) => config.enabled, () => null);
    return set === null ? 'offline' : set ? 'install' : 'unavailable';
  }
  if (!supported()) return 'unsupported';
  try {
    if (!(await pushConfig()).enabled) return 'unavailable';
  } catch {
    return 'offline';
  }
  if (Notification.permission === 'denied') return 'blocked';
  return (await subscription()) ? 'on' : 'off';
}

async function record(sub: PushSubscription, announce: boolean): Promise<void> {
  const { endpoint, keys } = sub.toJSON();
  await call('subscribe', { endpoint, keys, announce });
  kept.set(SYNCED_KEY, `${endpoint}|${Date.now()}`);
}

/** Asks the person, signs this device up and tells it so. Must start from their click. */
export async function turnOn(): Promise<PushState> {
  const permission = await Notification.requestPermission();
  if (permission !== 'granted') return permission === 'denied' ? 'blocked' : 'off';
  const config = await pushConfig();
  if (!config.enabled) return 'unavailable';
  const worker = await navigator.serviceWorker.ready;
  const applicationServerKey = keyBytes(config.key);
  let sub: PushSubscription;
  try {
    sub = await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey });
  } catch (error) {
    // Signed up under another key (the server's keys were changed): once more.
    const old = await worker.pushManager.getSubscription();
    if (!old) throw error;
    await old.unsubscribe();
    sub = await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey });
  }
  kept.set(`${ON_KEY}-${person}`, '1');
  await record(sub, true);
  window.dispatchEvent(new Event(PUSH_CHANGED));
  return 'on';
}

export async function turnOff(reason: 'turned_off' | 'signed_out' = 'turned_off'): Promise<void> {
  const sub = await subscription();
  if (reason === 'turned_off') kept.set(`${ON_KEY}-${person}`, null);
  if (!sub) return;
  await Promise.all([
    call('unsubscribe', { endpoint: sub.endpoint, reason }, reason === 'signed_out').catch(() => undefined),
    sub.unsubscribe().catch(() => false),
  ]);
  window.dispatchEvent(new Event(PUSH_CHANGED));
}

/** Clears from this device's tray what is no longer unread, and sets the number on the app's icon. */
export function tidy(unread: string[], count: number, clear = false): void {
  navigator.serviceWorker?.controller?.postMessage({ type: 'edify-notifications-sync', unread, count, clear });
}

/**
 * Keeps this device true: its tray and icon follow what was read anywhere,
 * and the server's copy of its address is refreshed once a day, or at once
 * when the browser replaced it. Signing out ends a device; signing in again
 * brings it back for the person who had turned it on here, and nobody else.
 */
export async function sync(userId: string, force = false): Promise<void> {
  person = userId;
  if (!supported() || needsHomeScreen() || Notification.permission !== 'granted') return;
  const config = await pushConfig();
  if (!config.enabled) return;
  tidy(config.unread, config.count);
  let sub = await subscription();
  if (!sub) {
    if (kept.get(`${ON_KEY}-${userId}`) !== '1') return;
    sub = await (await navigator.serviceWorker.ready).pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(config.key) });
  }
  const [endpoint, at] = kept.get(SYNCED_KEY).split('|');
  if (!force && endpoint === sub.endpoint && Date.now() - Number(at || 0) < DAY) return;
  await record(sub, false);
}

/** Signing out: the next person on this device must not be told the last one's work. */
export async function signOut(): Promise<void> {
  tidy([], 0, true);
  kept.set(SYNCED_KEY, null);
  if (supported() && Notification.permission === 'granted') await turnOff('signed_out');
}

const LATER_KEY = 'edify-push-later';
/** "Remind me later" is a week. */
const LATER = 7 * DAY;

export function askAgain(userId: string, now = Date.now()): boolean {
  return now - Number(kept.get(`${LATER_KEY}-${userId}`) || 0) > LATER;
}

export function remindLater(userId: string, now = Date.now()): void {
  kept.set(`${LATER_KEY}-${userId}`, String(now));
}
