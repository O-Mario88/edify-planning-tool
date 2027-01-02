import { describe, expect, it } from 'vitest';

import { clock, minutes, settingsFrom } from './notificationSettings';
import { PUSH_WORDS, isApple, keyBytes } from './push';
import { serviceWorker } from './serviceWorker';

describe('notifications on this device', () => {
  it('knows an iPhone and an iPad that says it is a Mac', () => {
    expect(isApple('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0)', 'iPhone', 5)).toBe(true);
    expect(isApple('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15)', 'MacIntel', 5)).toBe(true);
    expect(isApple('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15)', 'MacIntel', 0)).toBe(false);
  });
  it('reads the server key as the browser wants it', () => {
    expect([...keyBytes('BP_-')]).toEqual([4, 255, 254]);
  });
  it('offers a button only where one can help', () => {
    expect(Object.entries(PUSH_WORDS).filter(([, words]) => words.button).map(([state]) => state)).toEqual(['on', 'off', 'offline']);
  });
  it('is a worker the browser can run', () => {
    expect(() => new Function(serviceWorker('1'))).not.toThrow();
  });
});

describe('notification settings', () => {
  it('reads and writes times of day', () => {
    expect(clock(1260)).toBe('21:00');
    expect(minutes('06:05')).toBe(365);
    expect(minutes('')).toBe(-1);
    expect(minutes('25:00')).toBe(-1);
  });
  it('reads a box that is not ticked as off', () => {
    const form = new FormData();
    form.set('phone', 'on');
    form.set('messages.phone', 'on');
    form.set('quietFrom', '21:00');
    form.set('quietTo', '06:00');
    form.set('zone', 'Africa/Kampala');
    const read = settingsFrom(form, ['messages', 'hr']);
    expect(read).toMatchObject({ phone: true, email: false, sound: false, quietFrom: 1260, quietTo: 360 });
    expect(read.kinds).toEqual([
      { key: 'messages', label: '', phone: true, desktop: false, email: false },
      { key: 'hr', label: '', phone: false, desktop: false, email: false },
    ]);
  });
});
