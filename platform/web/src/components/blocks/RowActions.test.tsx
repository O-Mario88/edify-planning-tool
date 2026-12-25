import { describe, expect, it } from 'vitest';

import { placeOf } from './RowActions';

const view = { width: 1500, height: 1000 };
const list = { width: 176, height: 150 };
const at = (top: number, right = 1440) => ({ left: right - 92, right, top, bottom: top + 24 });

describe('placeOf', () => {
  it('drops down from the button, right-aligned on it', () => {
    expect(placeOf(at(300), list, view)).toEqual({ left: 1440 - 176, top: 328 });
  });
  it('opens up when only that side has room', () => {
    expect(placeOf(at(950), list, view)).toEqual({ left: 1440 - 176, top: 950 - 150 - 4 });
  });
  it('stays inside a narrow window', () => {
    expect(placeOf(at(300, 90), list, { width: 375, height: 700 }).left).toBe(4);
    expect(placeOf(at(300, 400), list, { width: 375, height: 700 }).left).toBe(375 - 176 - 4);
  });
});
