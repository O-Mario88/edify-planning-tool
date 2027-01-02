'use client';

/*
 * What every signed-in page does for this device's notifications: keeps its
 * tray and icon in step with what was read elsewhere, says in one line what
 * arrives while the app is in front, offers to turn them on the first time
 * on a phone, and ends them on sign-out.
 */
import Link from 'next/link';
import { usePathname, useRouter } from 'next/navigation';
import { useEffect, useState } from 'react';

import { BUTTON_OUTLINE, BUTTON_PRIMARY } from '@/components/blocks/buttons';
import { askAgain, pushState, remindLater, signOut, sync, turnOn } from '@/lib/push';

type Arrived = { title: string; body: string; url: string };

export function PushSupport({ userId, unread }: { userId: string; unread: number }) {
  const router = useRouter();
  const path = usePathname();
  const [arrived, setArrived] = useState<Arrived | null>(null);
  const [offer, setOffer] = useState<'off' | 'install' | null>(null);
  const [busy, setBusy] = useState(false);

  // The unread count moves when something is read here or anywhere.
  useEffect(() => {
    void sync(userId).catch(() => undefined); // offline: the next page tries again
  }, [unread, userId]);

  useEffect(() => {
    const fromWorker = (event: MessageEvent) => {
      const data = (event.data ?? {}) as { type?: string; shown?: boolean } & Partial<Arrived>;
      if (data.type === 'edify-push-resubscribe') void sync(userId, true).catch(() => undefined);
      if (data.type !== 'edify-notification') return;
      router.refresh();
      // The tray said it already, unless this page was the one in front.
      if (!data.shown && !document.hidden) setArrived({ title: data.title ?? 'Edify', body: data.body ?? '', url: data.url ?? '/notifications' });
    };
    const leaving = (event: SubmitEvent) => {
      const form = event.target as HTMLFormElement;
      if (form.getAttribute('action') !== '/auth/sign-out' || form.dataset.pushEnded) return;
      event.preventDefault();
      form.dataset.pushEnded = '1';
      // Signing out never waits long on this.
      void Promise.race([signOut().catch(() => undefined), new Promise((done) => setTimeout(done, 1500))]).then(() => form.submit());
    };
    navigator.serviceWorker?.addEventListener('message', fromWorker);
    document.addEventListener('submit', leaving, true);
    return () => {
      navigator.serviceWorker?.removeEventListener('message', fromWorker);
      document.removeEventListener('submit', leaving, true);
    };
  }, [router, userId]);

  useEffect(() => {
    if (!arrived) return;
    const timer = window.setTimeout(() => setArrived(null), 8000);
    return () => window.clearTimeout(timer);
  }, [arrived]);

  // Offered on a phone; a computer turns them on in the notification centre.
  useEffect(() => {
    if (!userId || !window.matchMedia('(max-width: 1023px)').matches || !askAgain(userId)) return;
    let here = true;
    void pushState().then((state) => {
      if (here && (state === 'off' || state === 'install')) setOffer(state);
    });
    return () => {
      here = false;
    };
  }, [userId]);

  const later = () => {
    remindLater(userId);
    setOffer(null);
  };
  const enable = async () => {
    setBusy(true);
    await turnOn().catch(() => undefined);
    setBusy(false);
    later();
  };

  const settings = path?.startsWith('/settings/notifications') || path === '/notifications';
  return (
    <>
      <div aria-live="polite" className="pointer-events-none fixed inset-x-0 top-3 z-50 flex justify-center px-4 lg:justify-end">
        {arrived ? (
          <div className="pointer-events-auto flex w-full max-w-sm items-start gap-3 rounded-[var(--radius-surface)] border border-[var(--edify-border)] bg-[var(--edify-surface-raised)] px-4 py-3 text-[13px] text-[var(--edify-text)] shadow-[var(--edify-shadow-lg)]">
            {/* The address marks it read and goes on to its record. */}
            <a href={arrived.url} className="min-w-0 flex-1">
              <strong className="block font-bold">{arrived.title}</strong>
              <span className="whitespace-pre-line text-[var(--edify-text-muted)]">{arrived.body}</span>
            </a>
            <button type="button" onClick={() => setArrived(null)} aria-label="Dismiss notification" className="-mr-2 -mt-1 grid h-8 w-8 place-items-center text-[16px]">
              ×
            </button>
          </div>
        ) : null}
      </div>
      {offer && !settings ? (
        <section
          aria-labelledby="push-offer"
          data-push-offer={offer}
          className="fixed inset-x-3 bottom-20 z-40 space-y-3 rounded-[var(--radius-surface)] border border-[var(--edify-border)] bg-[var(--edify-surface-raised)] p-4 text-[var(--edify-text)] shadow-[var(--edify-shadow-lg)]"
        >
          <h2 id="push-offer" className="text-[15px] font-bold">Stay updated with Edify</h2>
          <p className="text-[13px] text-[var(--edify-text-muted)]">
            Receive activity reminders, approval requests, messages and important updates directly on your phone, even when Edify is closed.
          </p>
          {offer === 'install' ? (
            <ol className="list-decimal space-y-1 pl-5 text-[13px]">
              <li>Tap Share in Safari.</li>
              <li>Tap Add to Home Screen, then Add.</li>
              <li>Open Edify from the Home Screen and turn notifications on.</li>
            </ol>
          ) : null}
          <div className="flex flex-wrap gap-2">
            {offer === 'off' ? (
              <button type="button" onClick={() => void enable()} disabled={busy} className={BUTTON_PRIMARY}>
                Enable Notifications
              </button>
            ) : (
              <Link href="/settings/notifications" className={BUTTON_PRIMARY}>
                Notification settings
              </Link>
            )}
            <button type="button" onClick={later} className={BUTTON_OUTLINE}>
              Remind Me Later
            </button>
          </div>
        </section>
      ) : null}
    </>
  );
}
