import type { Metadata } from 'next';
import Link from 'next/link';

import { BUTTON_OUTLINE } from '@/components/blocks/buttons';
import { PushToggle } from '@/components/notifications/PushToggle';
import { SettingsForm } from '@/components/notifications/SettingsForm';
import { TestNotification } from '@/components/notifications/TestNotification';
import { asReader } from '@/lib/auth';
import { gatewayJson } from '@/lib/gatewayJson';
import { NOTIFICATION_SETTINGS_PATH, deviceLine } from '@/lib/notificationSettings';
import type { NotificationDevice, NotificationSettings } from '@/lib/notificationSettings';

import { removeDevice, saveNotificationSettings } from './actions';

export const metadata: Metadata = { title: 'Notification settings · Edify' };

const HELP = [
  ['Nothing arrives', 'Check that this device says On above, then send a test. A phone in Do Not Disturb or Focus keeps them silent.'],
  ['It says Blocked', "Allow notifications for Edify in the browser's site settings. On a phone, also check Settings, then Notifications."],
  ['On an iPhone or iPad', 'Open Edify from the Home Screen, not from Safari. If it is not there, tap Share, then Add to Home Screen.'],
  ['On an Android phone', 'If they arrive late, allow the browser to run in the background in the phone\'s battery settings.'],
  ['On a Mac or Windows computer', "Allow notifications for your browser in the computer's own notification settings. The browser must be running."],
] as const;

/* Settings, then Notifications (docs/migration/202-phone-notifications.md). */
export default async function NotificationSettingsPage() {
  const [settings, { devices }] = await asReader((token) =>
    Promise.all([
      gatewayJson<NotificationSettings>('/api/v1/notifications/settings', token),
      gatewayJson<{ devices: NotificationDevice[] }>('/api/v1/notifications/push/devices', token),
    ]),
  );
  const save = saveNotificationSettings.bind(null, settings.kinds.map((kind) => kind.key));
  return (
    <div className="mx-auto max-w-[900px] space-y-4 px-4 pb-24 pt-5 sm:px-6 lg:pb-8" data-page={NOTIFICATION_SETTINGS_PATH}>
      <div data-block="header">
        <Link href="/settings" className="text-[length:var(--edify-text-label-size)] font-semibold text-[var(--brand-primary-text)] hover:underline">Settings</Link>
        <h1 className="text-[length:var(--edify-text-display-size)] font-bold leading-[1.15] text-[var(--edify-text)]">Notifications</h1>
      </div>

      <section aria-labelledby="this-device" className="card space-y-3 p-4">
        <h2 id="this-device" className="text-[15px] font-bold">This device</h2>
        <PushToggle />
        <TestNotification />
      </section>

      <section aria-labelledby="devices" className="card space-y-2 p-4">
        <h2 id="devices" className="text-[15px] font-bold">Your devices</h2>
        {devices.length === 0 ? <p className="text-[13px] text-[var(--edify-text-muted)]">No phone or computer is turned on yet.</p> : null}
        <ul className="divide-y divide-[var(--edify-border)]">
          {devices.map((device) => (
            <li key={device.id} className="flex flex-wrap items-center justify-between gap-3 py-2 text-[13px]">
              <span>
                <span className="block font-semibold text-[var(--edify-text)]">{device.label}</span>
                <span className="block text-[var(--edify-text-muted)]">{deviceLine(device)}</span>
              </span>
              <form action={removeDevice.bind(null, device.id)}>
                <button type="submit" className={BUTTON_OUTLINE} aria-label={`Remove ${device.label}`}>Remove</button>
              </form>
            </li>
          ))}
        </ul>
      </section>

      <SettingsForm settings={settings} save={save} />

      <section aria-labelledby="help" className="card space-y-2 p-4">
        <h2 id="help" className="text-[15px] font-bold">If notifications don&apos;t arrive</h2>
        <dl className="space-y-2 text-[13px]">
          {HELP.map(([what, how]) => (
            <div key={what}>
              <dt className="font-semibold text-[var(--edify-text)]">{what}</dt>
              <dd className="text-[var(--edify-text-muted)]">{how}</dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}
