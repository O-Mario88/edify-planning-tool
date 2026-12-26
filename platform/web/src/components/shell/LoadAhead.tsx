'use client';

/*
 * Loads the next page before it is asked for: the link being pointed at or
 * touched, and, once the open page has settled, the reader's usual next
 * pages, one at a time. Which pages, and on which devices, is
 * lib/loadAhead.ts's. What was loaded is used for half a minute at most
 * (staleTimes in next.config.ts) and dropped as soon as anything is saved.
 */
import type { PrefetchOptions } from 'next/dist/shared/lib/app-router-context.shared-runtime';
import { usePathname, useRouter } from 'next/navigation';
import { useEffect } from 'react';

import { affords, aheadOf } from '@/lib/loadAhead';
import type { Device } from '@/lib/loadAhead';

const WHOLE = { kind: 'full' } as unknown as PrefetchOptions;
/** Pointing for this long is meaning to open it. */
const MEANT_MS = 80;
const SETTLED_MS = 1500;
const USUAL = 3;

export function LoadAhead({ usual }: { usual: readonly string[] }) {
  const router = useRouter();
  const here = usePathname();
  const pages = usual.join(' ');

  useEffect(() => {
    let meant: ReturnType<typeof setTimeout> | undefined;
    const pointed = (event: Event) => {
      clearTimeout(meant);
      const link = event.target instanceof Element ? event.target.closest('a[href]') : null;
      const page = aheadOf(link?.getAttribute('href'), here);
      if (!page || affords(navigator as Device) === 'nothing') return;
      meant = setTimeout(() => router.prefetch(page, WHOLE), event.type === 'pointerover' ? MEANT_MS : 0);
    };
    const kinds = ['pointerover', 'touchstart', 'focusin'] as const;
    for (const kind of kinds) document.addEventListener(kind, pointed, { passive: true });
    return () => {
      clearTimeout(meant);
      for (const kind of kinds) document.removeEventListener(kind, pointed);
    };
  }, [here, router]);

  useEffect(() => {
    const next = pages.split(' ').map((page) => aheadOf(page, here)).filter((page) => page !== null).slice(0, USUAL);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const one = () => {
      const page = next.shift();
      if (!page || document.visibilityState !== 'visible' || affords(navigator as Device) !== 'pages') return;
      router.prefetch(page, WHOLE);
      timer = setTimeout(one, SETTLED_MS);
    };
    timer = setTimeout(one, SETTLED_MS);
    return () => clearTimeout(timer);
  }, [here, pages, router]);

  return null;
}
