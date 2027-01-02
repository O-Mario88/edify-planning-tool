'use client';

/*
 * Keeps the app useful without a signal: registers the service worker that
 * shows /offline, says who is signed in to the field outbox
 * (public/field-outbox.js), sends what it kept once there is a connection,
 * and shows what is still waiting.
 */
import Script from 'next/script';
import { useRouter } from 'next/navigation';
import { useCallback, useEffect, useState } from 'react';

import type { FieldOutbox } from '@/lib/fieldOutbox';
import { keepDay } from '@/lib/myDay';

export function OfflineSupport({ userId, role = '' }: { userId: string; role?: string }) {
  const router = useRouter();
  const [outbox, setOutbox] = useState<FieldOutbox | null>(null);
  const [waiting, setWaiting] = useState({ all: 0, stuck: 0 });
  const [told, setTold] = useState('');

  const ready = useCallback(() => {
    const loaded = window.EdifyFieldOutbox;
    if (!loaded) return;
    try {
      window.localStorage.setItem(loaded.OWNER_KEY, userId);
    } catch {
      return; // no storage, so nothing can be kept either
    }
    setOutbox(loaded);
  }, [userId]);

  useEffect(() => {
    if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => undefined);
  }, []);

  // The plan of the days ahead, kept again whenever the app comes to the front.
  useEffect(() => {
    const keep = () => {
      if (document.visibilityState === 'visible') void keepDay(userId, role);
    };
    keep();
    document.addEventListener('visibilitychange', keep);
    window.addEventListener('online', keep);
    return () => {
      document.removeEventListener('visibilitychange', keep);
      window.removeEventListener('online', keep);
    };
  }, [userId, role]);

  useEffect(() => {
    if (!outbox) return;
    const count = () => {
      outbox.list().then((entries) => setWaiting({ all: entries.length, stuck: entries.filter((entry) => entry.status === 'attention').length }), () => undefined);
    };
    const send = () => {
      void outbox.sendAll().then((sent) => {
        if (!sent) return;
        setTold(`Sent ${sent} saved ${sent === 1 ? 'action' : 'actions'}.`);
        router.refresh();
      });
    };
    const fromWorker = (event: MessageEvent) => {
      if ((event.data as { type?: string } | null)?.type === 'edify-outbox-replay') send();
    };
    count();
    send();
    window.addEventListener(outbox.CHANGED, count);
    window.addEventListener('online', send);
    navigator.serviceWorker?.addEventListener('message', fromWorker);
    return () => {
      window.removeEventListener(outbox.CHANGED, count);
      window.removeEventListener('online', send);
      navigator.serviceWorker?.removeEventListener('message', fromWorker);
    };
  }, [outbox, router]);

  useEffect(() => {
    if (!told) return;
    const timer = window.setTimeout(() => setTold(''), 6000);
    return () => window.clearTimeout(timer);
  }, [told]);

  const words = told || (waiting.stuck
    ? `${waiting.stuck} saved ${waiting.stuck === 1 ? 'action needs' : 'actions need'} attention`
    : waiting.all ? `${waiting.all} saved ${waiting.all === 1 ? 'action' : 'actions'} waiting to send` : '');
  return (
    <>
      <Script src="/field-outbox.js" strategy="afterInteractive" onReady={ready} />
      <div aria-live="polite" className="pointer-events-none fixed inset-x-0 bottom-20 z-40 flex justify-center px-4 lg:bottom-6 lg:justify-end">
        {words ? (
          // A file of its own, not a page the router can draw.
          // eslint-disable-next-line @next/next/no-html-link-for-pages
          <a href="/offline" className="pointer-events-auto rounded-full border border-[var(--edify-border)] bg-[var(--edify-surface-raised)] px-4 py-2.5 text-[length:var(--edify-text-label-size)] font-semibold text-[var(--edify-text)] shadow-[var(--edify-shadow-lg)] hover:underline">
            {words}
          </a>
        ) : null}
      </div>
    </>
  );
}
