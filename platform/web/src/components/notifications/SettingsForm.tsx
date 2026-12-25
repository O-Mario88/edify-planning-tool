'use client';

/* Which kinds of notification reach which channel, and how (owner, 2026-12-26). */
import { useActionState } from 'react';

import { BUTTON_PRIMARY } from '@/components/blocks/buttons';
import { CHANNELS, clock } from '@/lib/notificationSettings';
import type { NotificationSettings } from '@/lib/notificationSettings';

const BOX = 'h-4 w-4 rounded-[4px] border border-[var(--edify-border-strong)] accent-[var(--brand-primary)]';
const TIME = 'h-9 rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface)] px-2 text-[13px] text-[var(--edify-text)]';

function Choice({ name, on, label, hint }: { name: string; on: boolean; label: string; hint?: string }) {
  return (
    <label className="flex min-h-11 cursor-pointer items-start gap-3 py-2 text-[13px]">
      <input type="checkbox" name={name} defaultChecked={on} className={`${BOX} mt-0.5 shrink-0`} />
      <span>
        <span className="block font-semibold text-[var(--edify-text)]">{label}</span>
        {hint ? <span className="block text-[var(--edify-text-muted)]">{hint}</span> : null}
      </span>
    </label>
  );
}

export function SettingsForm({ settings, save }: { settings: NotificationSettings; save: (before: string, form: FormData) => Promise<string> }) {
  const [told, submit, saving] = useActionState(save, '');
  return (
    <form action={submit} className="space-y-4">
      <section aria-labelledby="kinds" className="card space-y-3 p-4">
        <h2 id="kinds" className="text-[15px] font-bold">What you are told about</h2>
        <p className="text-[13px] text-[var(--edify-text-muted)]">Everything is always in the app. Urgent notices reach you whatever you choose here.</p>
        <table data-fits-phone className="w-full table-fixed border-collapse text-[13px]">
          <thead>
            <tr className="border-b border-[var(--edify-border)] text-[12px] text-[var(--edify-text-muted)]">
              <th scope="col" className="w-[36%] py-2 text-left font-semibold">Category</th>
              <th scope="col" className="py-2 text-center font-semibold">In-app</th>
              {CHANNELS.map((channel) => (
                <th key={channel.key} scope="col" className="py-2 text-center font-semibold">{channel.label}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {settings.kinds.map((kind) => (
              <tr key={kind.key} className="border-b border-[var(--edify-border)] last:border-0">
                <th scope="row" className="py-1 pr-2 text-left font-semibold text-[var(--edify-text)]">{kind.label}</th>
                <td className="text-center text-[var(--edify-text-muted)]">
                  <span aria-hidden="true">✓</span>
                  <span className="sr-only">Always on</span>
                </td>
                {CHANNELS.map((channel) => (
                  <td key={channel.key} className="p-0 text-center">
                    <label className="inline-grid h-11 w-11 cursor-pointer place-items-center">
                      <span className="sr-only">{`${kind.label}, ${channel.label}`}</span>
                      <input type="checkbox" name={`${kind.key}.${channel.key}`} defaultChecked={kind[channel.key]} className={BOX} />
                    </label>
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </section>

      <section aria-labelledby="how" className="card space-y-1 p-4">
        <h2 id="how" className="text-[15px] font-bold">How you are told</h2>
        <Choice name="phone" on={settings.phone} label="Phone and desktop notifications" hint="On every device you turned on. Off stops them all, except urgent notices." />
        <Choice name="email" on={settings.email} label="Email" />
        <Choice name="sound" on={settings.sound} label="Sound" />
        <Choice name="vibration" on={settings.vibration} label="Vibration" />
        <Choice name="previews" on={settings.previews} label="Show message previews" hint="A message's words on the lock screen. Pay, HR, loans and sums of money never show there." />
        <Choice name="dailySummary" on={settings.dailySummary} label="Daily activity summary" hint="Your plan each morning, and what is still unread." />
      </section>

      <section aria-labelledby="quiet" className="card space-y-1 p-4">
        <h2 id="quiet" className="text-[15px] font-bold">Quiet hours</h2>
        <Choice name="quietOn" on={settings.quietOn} label="Hold notifications during quiet hours" hint="They arrive when quiet hours end. Urgent notices still come through." />
        <div className="flex flex-wrap items-center gap-3 text-[13px]">
          <label className="flex items-center gap-2">From <input type="time" name="quietFrom" required defaultValue={clock(settings.quietFrom)} className={TIME} /></label>
          <label className="flex items-center gap-2">To <input type="time" name="quietTo" required defaultValue={clock(settings.quietTo)} className={TIME} /></label>
          <span className="text-[var(--edify-text-muted)]">{settings.zone.replace('_', ' ')} time</span>
          <input type="hidden" name="zone" value={settings.zone} />
        </div>
      </section>

      <div className="flex items-center gap-3">
        <button type="submit" disabled={saving} className={BUTTON_PRIMARY}>Save settings</button>
        <span role="status" className="text-[13px] font-semibold">{saving ? '' : told}</span>
      </div>
    </form>
  );
}
