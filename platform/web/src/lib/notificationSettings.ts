import { home } from '@/lib/home';

/** A person's notification settings, as the gateway keeps them (GET and POST /api/v1/notifications/settings). */
export type NotificationKind = { key: string; label: string; phone: boolean; desktop: boolean; email: boolean };

export type NotificationSettings = {
  phone: boolean;
  email: boolean;
  sound: boolean;
  vibration: boolean;
  previews: boolean;
  dailySummary: boolean;
  quietOn: boolean;
  /** Minutes after midnight in `zone`. */
  quietFrom: number;
  quietTo: number;
  zone: string;
  kinds: NotificationKind[];
};

export type NotificationDevice = { id: string; label: string; kind: string; added: string; lastTold: string | null; trouble: string };

export const NOTIFICATION_SETTINGS_PATH = '/settings/notifications';
export const CHANNELS = [
  { key: 'phone', label: 'Phone' },
  { key: 'desktop', label: 'Desktop' },
  { key: 'email', label: 'Email' },
] as const;

/** 1260 is "21:00". */
export function clock(minutes: number): string {
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`;
}

/** "21:00" is 1260; anything else is -1, which the gateway refuses. */
export function minutes(text: string): number {
  const found = /^([01]\d|2[0-3]):([0-5]\d)/.exec(text);
  return found ? Number(found[1]) * 60 + Number(found[2]) : -1;
}

/** What the form sends: a box that is not ticked is not sent, so every one is read by name. */
export function settingsFrom(form: FormData, kinds: readonly string[]): NotificationSettings {
  const on = (name: string) => form.get(name) === 'on';
  return {
    phone: on('phone'),
    email: on('email'),
    sound: on('sound'),
    vibration: on('vibration'),
    previews: on('previews'),
    dailySummary: on('dailySummary'),
    quietOn: on('quietOn'),
    quietFrom: minutes(String(form.get('quietFrom') ?? '')),
    quietTo: minutes(String(form.get('quietTo') ?? '')),
    zone: String(form.get('zone') ?? ''),
    kinds: kinds.map((key) => ({ key, label: '', phone: on(`${key}.phone`), desktop: on(`${key}.desktop`), email: on(`${key}.email`) })),
  };
}

export function deviceLine(device: NotificationDevice): string {
  const day = (iso: string) => new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: home().timeZone });
  if (device.trouble) return `Added ${day(device.added)}. The last notification did not get through.`;
  return device.lastTold ? `Added ${day(device.added)}. Last told ${day(device.lastTold)}.` : `Added ${day(device.added)}. Not told yet.`;
}
