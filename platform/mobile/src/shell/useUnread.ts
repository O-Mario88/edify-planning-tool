import { useEffect, useState } from 'react';
import { AppState } from 'react-native';

import type { EdifyApi, Unread } from '../api/edifyApi';

const NONE: Unread = { messages: 0, notifications: 0 };

/** The top bar's unread figures, asked again on each page and whenever the app
 * comes back to the front. With no signal the last figures stay. */
export function useUnread(api: EdifyApi, page: string): Unread {
  const [unread, setUnread] = useState(NONE);
  useEffect(() => {
    let isCurrent = true;
    const ask = () => void api.getUnread().then((answer) => isCurrent && setUnread((now) => ({ ...now, ...answer })));
    ask();
    const listener = AppState.addEventListener('change', (state) => state === 'active' && ask());
    return () => {
      isCurrent = false;
      listener.remove();
    };
  }, [api, page]);
  return unread;
}
