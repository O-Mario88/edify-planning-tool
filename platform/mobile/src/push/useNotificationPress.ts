/** Opens the exact record a pressed notification is about, also when the press started the app. */
import { useLastNotificationResponse, clearLastNotificationResponse } from 'expo-notifications';
import { useEffect } from 'react';
import { AppState } from 'react-native';

import type { EdifyApi } from '../api/edifyApi';
import { openPressed, showWhileOpen, syncPhone } from './phone';

export function useNotificationPress(api: EdifyApi, userId: string, open: (url: string) => void): void {
  const response = useLastNotificationResponse();
  useEffect(() => {
    if (!response) return;
    clearLastNotificationResponse();
    // Unreachable: the notification centre still holds it.
    openPressed(api, response.notification.request).then(open, () => open('/notifications'));
  }, [api, open, response]);

  useEffect(() => {
    showWhileOpen();
    const sync = () => void syncPhone(api, userId).catch(() => undefined); // offline: the next opening tries again
    sync();
    const watch = AppState.addEventListener('change', (state) => {
      if (state === 'active') sync();
    });
    return () => watch.remove();
  }, [api, userId]);
}
