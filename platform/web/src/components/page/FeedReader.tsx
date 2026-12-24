'use client';

/*
 * A Document Library document read on its page (pages/documents/viewer.html
 * with document-reading-tracker.js): the PDF in place, its download and
 * print, and, when a response is owed, the active reading time against the
 * time asked for. Only seconds on a visible, focused page in use are sent;
 * the gateway bounds what each heartbeat is credited.
 */
import { useCallback, useEffect, useRef, useState } from 'react';

import type { PageReader } from '@/gen/edify/screens/v1/page_pb';
import { durationLabel, isReading, readingProgress, readingStatus } from '@/lib/reading';

import { BUTTON_OUTLINE } from '../blocks/buttons';

const BEAT_MS = 15_000;
const ACTIVITY = ['pointerdown', 'keydown', 'touchstart', 'scroll'] as const;

/** The version's active seconds, counted here and settled by each heartbeat's answer. */
function useReadingTime(reader: PageReader): number {
  const { versionId, pageCount } = reader;
  const [seconds, setSeconds] = useState(reader.activeSeconds);
  const pending = useRef(0);
  const busy = useRef(false);

  const beat = useCallback(async (keepalive = false) => {
    if (busy.current) return;
    busy.current = true;
    const delta = pending.current;
    try {
      const res = await fetch(`/api/documents/engagement/${encodeURIComponent(versionId)}`, {
        method: 'POST',
        keepalive,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ page: pageCount || 1, active_delta_seconds: delta }),
      });
      if (!res.ok) return;
      const answer = (await res.json()) as { active_seconds?: number };
      pending.current = Math.max(0, pending.current - delta);
      setSeconds((answer.active_seconds ?? 0) + pending.current);
    } catch {
      // Reading stays available while the count cannot be sent.
    } finally {
      busy.current = false;
    }
  }, [versionId, pageCount]);

  useEffect(() => {
    if (!versionId) return undefined;
    let last = performance.now();
    const active = () => { last = performance.now(); };
    const leave = () => void beat(true);
    const turned = () => {
      if (document.visibilityState !== 'visible') return leave();
      active();
      return void beat();
    };
    ACTIVITY.forEach((name) => window.addEventListener(name, active, { passive: true }));
    window.addEventListener('focus', active);
    window.addEventListener('blur', leave);
    window.addEventListener('pagehide', leave);
    document.addEventListener('visibilitychange', turned);
    const tick = window.setInterval(() => {
      if (!isReading(document.visibilityState === 'visible', document.hasFocus(), performance.now() - last)) return;
      pending.current += 1;
      setSeconds((now) => now + 1);
    }, 1000);
    const send = window.setInterval(() => { if (pending.current > 0) void beat(); }, BEAT_MS);
    void beat();
    return () => {
      ACTIVITY.forEach((name) => window.removeEventListener(name, active));
      window.removeEventListener('focus', active);
      window.removeEventListener('blur', leave);
      window.removeEventListener('pagehide', leave);
      document.removeEventListener('visibilitychange', turned);
      window.clearInterval(tick);
      window.clearInterval(send);
    };
  }, [versionId, beat]);
  return seconds;
}

function ReadingTime({ reader, seconds }: { readonly reader: PageReader; readonly seconds: number }) {
  const progress = readingProgress(seconds, reader.requiredSeconds);
  return (
    <section aria-label="Your reading" className="card space-y-2 p-4 shadow-[var(--edify-shadow-sm)]">
      {reader.inline ? null : (
        <p><strong>This document requires your response.</strong> {reader.reason}</p>
      )}
      <p className="text-[var(--edify-text-muted)]">
        Active reading time <strong className="tabular-nums">{durationLabel(seconds)}</strong> of {durationLabel(reader.requiredSeconds)} required
        {' · '}<strong>{readingStatus(seconds, reader.requiredSeconds)}</strong>
      </p>
      <div role="progressbar" aria-label="Required active reading time" aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}
        className="h-1.5 overflow-hidden rounded-full bg-[var(--edify-border)]">
        <div className="h-full bg-[var(--edify-primary)]" style={{ width: `${progress}%` }} />
      </div>
      <p className="text-[length:var(--edify-text-micro-size)] text-[var(--edify-text-muted)]">{reader.note}</p>
    </section>
  );
}

export function FeedReader({ reader }: { readonly reader: PageReader }) {
  const seconds = useReadingTime(reader);
  const frame = useRef<HTMLIFrameElement>(null);
  const print = async () => {
    // Recorded as begun, never as done; printing goes on if it cannot be.
    await fetch(reader.printHref, { method: 'POST' }).catch(() => undefined);
    const page = frame.current?.contentWindow ?? window;
    page.focus();
    page.print();
  };
  return (
    <div data-block="reader" className="space-y-3">
      {reader.required ? <ReadingTime reader={reader} seconds={seconds} /> : null}
      {reader.inline ? null : (
        <>
          {reader.downloadHref || (reader.printHref && reader.previewHref) ? (
            <div className="flex flex-wrap gap-2">
              {reader.downloadHref ? <a href={reader.downloadHref} className={BUTTON_OUTLINE}>Download</a> : null}
              {reader.printHref && reader.previewHref ? <button type="button" className={BUTTON_OUTLINE} onClick={() => void print()}>Print</button> : null}
            </div>
          ) : null}
          {reader.previewHref ? (
            <iframe ref={frame} src={reader.previewHref} title={`${reader.title} document preview`}
              className="card h-[75vh] min-h-[420px] w-full shadow-[var(--edify-shadow-sm)]" />
          ) : (
            <div className="card px-4 py-10 text-center">
              <p className="font-semibold">Preview unavailable</p>
              <p className="mt-1 text-[var(--edify-text-muted)]">{reader.unavailable}</p>
            </div>
          )}
        </>
      )}
    </div>
  );
}
