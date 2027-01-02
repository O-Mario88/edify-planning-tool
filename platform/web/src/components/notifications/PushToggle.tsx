'use client';

/* Turns notifications on or off for this phone or computer, or says why it cannot. */
import { useEffect, useState } from 'react';

import { BUTTON_OUTLINE, BUTTON_PRIMARY } from '@/components/blocks/buttons';
import { PUSH_CHANGED, PUSH_WORDS, pushState, turnOff, turnOn } from '@/lib/push';
import type { PushState } from '@/lib/push';

export function PushToggle() {
  const [state, setState] = useState<PushState | null>(null);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState('');

  useEffect(() => {
    let here = true;
    const look = () => {
      void pushState().then((now) => {
        if (here) setState(now);
      });
    };
    look();
    window.addEventListener(PUSH_CHANGED, look);
    document.addEventListener('visibilitychange', look);
    return () => {
      here = false;
      window.removeEventListener(PUSH_CHANGED, look);
      document.removeEventListener('visibilitychange', look);
    };
  }, []);

  const press = async () => {
    setBusy(true);
    setTrouble('');
    try {
      if (state === 'on') {
        await turnOff();
        setState('off');
      } else if (state === 'off') {
        setState(await turnOn());
      } else {
        setState(await pushState());
      }
    } catch {
      setTrouble('Notifications could not be turned on. Check your connection and try again.');
    } finally {
      setBusy(false);
    }
  };

  const words = state ? PUSH_WORDS[state] : { button: '', line: 'Checking this device…' };
  return (
    <div className="flex flex-wrap items-center justify-between gap-3" data-push-state={state ?? 'checking'}>
      <p role="status" className="min-w-0 flex-1 basis-60 text-[13px] text-[var(--edify-text-muted)]">
        {trouble || words.line}
      </p>
      {words.button ? (
        <button type="button" onClick={() => void press()} disabled={busy} className={state === 'off' ? BUTTON_PRIMARY : BUTTON_OUTLINE}>
          {words.button}
        </button>
      ) : null}
    </div>
  );
}
