/**
 * Fetches the pages in the bottom bar before they are asked for, so that
 * they open at once: only over Wi-Fi with a working connection, one at a
 * time, some seconds after the app settles, and not one read in the last
 * minutes. Mobile data is never spent on it.
 */
import * as Network from 'expo-network';
import { useEffect } from 'react';

import type { EdifyApi } from '../api/edifyApi';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import { pageName } from './keptAnswers';
import { useOffline } from './OfflineContext';

const SETTLED_MS = 4_000;
const BETWEEN_MS = 1_000;
export const FRESH_MS = 5 * 60 * 1000;

/** The pages to fetch, of the addresses in the bar: those PageScreen draws and may keep. */
export function pagesAhead(urls: readonly string[]): string[] {
  return urls.map((url) => url.split(/[?#]/)[0] ?? '').filter((path) => path !== '/schools' && path !== '/home' && pageName(path, {}) !== '');
}

const isOnWifi = async () => {
  const network = await Network.getNetworkStateAsync().catch(() => null);
  return network?.type === Network.NetworkStateType.WIFI && network.isConnected === true && network.isInternetReachable !== false;
};

export function usePagesAhead(api: EdifyApi, urls: readonly string[]) {
  const { keepAhead } = useOffline();
  const pages = pagesAhead(urls).join(' ');
  useEffect(() => {
    if (!pages) return undefined;
    const waiting = pages.split(' ');
    let timer: ReturnType<typeof setTimeout> | undefined;
    let isOver = false;
    const next = async () => {
      const path = waiting.shift();
      if (!path || isOver || !(await isOnWifi())) return;
      await keepAhead(pageName(path, {}), GetPageResponseSchema, () => api.getPage(path, {}), FRESH_MS, (answer) => !answer.redirect && !answer.error).catch(() => undefined);
      if (!isOver) timer = setTimeout(() => void next(), BETWEEN_MS);
    };
    timer = setTimeout(() => void next(), SETTLED_MS);
    return () => {
      isOver = true;
      clearTimeout(timer);
    };
  }, [api, keepAhead, pages]);
}
