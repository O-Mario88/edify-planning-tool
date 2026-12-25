'use client';

import { useState } from 'react';

import { BUTTON_OUTLINE } from '@/components/blocks/buttons';
import { sendTest } from '@/lib/push';

export function TestNotification() {
  const [told, setTold] = useState('');
  const [busy, setBusy] = useState(false);
  const send = async () => {
    setBusy(true);
    try {
      const { devices } = await sendTest();
      setTold(devices === 0 ? 'No device is turned on yet. Turn this one on first.' : `Sent to ${devices} ${devices === 1 ? 'device' : 'devices'}. It should arrive within a few seconds.`);
    } catch (error) {
      // The server's own words, such as that they are off in the settings.
      setTold(error instanceof Error && !error.message.startsWith('push ') && !(error instanceof TypeError) ? error.message : 'The test could not be sent. Try again.');
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-wrap items-center gap-3">
      <button type="button" onClick={() => void send()} disabled={busy} className={BUTTON_OUTLINE}>Send test notification</button>
      <span role="status" className="text-[13px] text-[var(--edify-text-muted)]">{told}</span>
    </div>
  );
}
