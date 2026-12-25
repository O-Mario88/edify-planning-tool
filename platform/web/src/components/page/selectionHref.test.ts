import { expect, it } from 'vitest';

import { drawerFromHash } from '@/lib/feedPage';

import { selectionHref } from './selectionHref';

it.each([
  ['/projects/planning/bulk-schedule', 'assignments', '/projects/planning/bulk-schedule?assignments=first,second'],
  ['/planning/bulk-schedule-drawer', 'school_ids', '/planning/bulk-schedule-drawer?school_ids=first,second'],
  ['/planning/bulk-schedule-drawer?fy=2027', 'school_ids', '/planning/bulk-schedule-drawer?fy=2027&school_ids=first,second'],
])('opens %s over the page for the ticked rows', (href, param, expected) => {
  const link = selectionHref('https://legacy.example/planning?fy=2026', { href, param }, ['first', 'second']);
  expect(link.startsWith('https://legacy.example/planning?fy=2026#drawer=')).toBe(true);
  expect(drawerFromHash(link)?.path).toBe(expected);
});
