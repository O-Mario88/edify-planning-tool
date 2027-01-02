import type { EdifyApi } from '../api/edifyApi';

export function useNotificationPress(_api: EdifyApi, _userId: string, _open: (url: string) => void): void {
  // The web app's own service worker opens its notifications.
}
