import { describe, expect, it } from 'vitest';

import { affords, aheadOf } from './loadAhead';

describe('loading pages ahead', () => {
  it('loads the pages of the working day', () => {
    expect(aheadOf('/my-plan', '/dashboard')).toBe('/my-plan');
    expect(aheadOf('/schools/42?tab=visits#top', '/schools')).toBe('/schools/42?tab=visits');
  });

  it('never loads money, decisions, messages, files or the page already open', () => {
    for (const href of ['/accounts/payments', '/fund-requests/weekly', '/priorities/approvals', '/messages', '/settings', '/schools/export', '/my-plan/export?format=xlsx', '/schoolsx', 'https://elsewhere.example/schools', '//elsewhere.example/schools', '#top', null]) {
      expect(aheadOf(href, '/dashboard'), String(href)).toBeNull();
    }
    expect(aheadOf('/my-plan/', '/my-plan')).toBeNull();
  });

  it('spends no mobile data where it is short', () => {
    expect(affords({ connection: { saveData: true, effectiveType: '4g' } })).toBe('nothing');
    expect(affords({ connection: { effectiveType: '2g' } })).toBe('nothing');
    expect(affords({ onLine: false })).toBe('nothing');
    expect(affords({ connection: { effectiveType: '3g' } })).toBe('pointed');
    expect(affords({ deviceMemory: 2 })).toBe('pointed');
    expect(affords({})).toBe('pages');
  });
});
