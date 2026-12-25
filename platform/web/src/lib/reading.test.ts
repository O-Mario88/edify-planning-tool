import { describe, expect, it } from 'vitest';

import { durationLabel, isReading, readingProgress, readingStatus } from './reading';

describe('reading time', () => {
  it('says the time as minutes and seconds', () => {
    expect([durationLabel(0), durationLabel(59), durationLabel(125), durationLabel(-3)]).toEqual(['0s', '59s', '2m 5s', '0s']);
  });
  it('compares it with the time asked for', () => {
    expect([readingStatus(0, 60), readingStatus(30, 60), readingStatus(60, 60), readingStatus(9, 0)]).toEqual([
      'Did not read', 'Partial read', 'Completed reading', 'Not monitored',
    ]);
    expect([readingProgress(30, 60), readingProgress(90, 60), readingProgress(5, 0)]).toEqual([50, 100, 0]);
  });
  it('counts only a visible, focused page in use', () => {
    expect(isReading(true, true, 1000)).toBe(true);
    expect(isReading(false, true, 0)).toBe(false);
    expect(isReading(true, false, 0)).toBe(false);
    expect(isReading(true, true, 120_001)).toBe(false);
  });
});
