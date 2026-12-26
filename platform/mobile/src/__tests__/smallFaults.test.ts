import { stillToFill } from '../offline/stillToFill';
import type { QueuedForm, SavedForm } from '../offline/store';
import { badgeCount, unreadName } from '../shell/badge';
import { leadRoom } from '../ui/page/leadRoom';
import { rowKeysOf } from '../ui/page/rowKeys';
import type { PageRow } from '../gen/edify/screens/v1/page_pb';

describe('a planned visit filled in with no signal', () => {
  const kept = { path: '/my-plan/a1/complete-drawer', keptOn: '2026-12-26' } as SavedForm;
  const other = { path: '/my-plan/b2/complete-drawer', keptOn: '2026-12-26' } as SavedForm;
  const at = new Date(2026, 11, 26, 10).getTime();
  const sent = (status: QueuedForm['status']) => ({ id: 'q', path: kept.path, status, createdAt: at, updatedAt: at }) as QueuedForm;

  test('is not offered again while it waits, and leaves the list once sent', () => {
    expect(stillToFill([kept, other], [])).toEqual({ forms: [kept, other], filled: [] });
    expect(stillToFill([kept, other], [sent('pending_sync')])).toEqual({ forms: [other], filled: [sent('pending_sync')] });
    expect(stillToFill([kept, other], [sent('failed')]).filled).toHaveLength(1);
    expect(stillToFill([kept, other], [sent('synced')])).toEqual({ forms: [other], filled: [] });
  });

  test('is offered again when the server gave it out again later', () => {
    const again = { ...kept, keptOn: '2026-12-28' };
    expect(stillToFill([again], [sent('synced')]).forms).toEqual([again]);
  });
});

test('names beside figures wrap to show the figures; other tables keep their widths', () => {
  const column = (label: string, numeric = true) => ({ label, numeric });
  const figures = [column('Part of the plan', false), column('Planned'), column('Target')];
  expect(leadRoom([300, 90, 80], figures, [], 360)).toEqual({ widths: [190, 90, 80], isClose: false });
  expect(leadRoom([100, 90, 80], figures, [], 360)).toEqual({ widths: [100, 90, 80], isClose: false });
  const words = [column('School', false), column('District', false), column('Target')];
  expect(leadRoom([300, 90, 80], words, [], 360)).toEqual({ widths: [300, 90, 80], isClose: false });
});

test('the unread mark says how many, and is not drawn for none', () => {
  expect([badgeCount(0), badgeCount(3), badgeCount(138)]).toEqual(['', '3', '99+']);
  expect(unreadName('Messages', 3)).toBe('Messages, 3 unread');
  expect(unreadName('Messages', 0)).toBe('Messages');
});

test('two rows for one school have keys of their own', () => {
  const row = { pickId: '', detailsHref: '', cells: [{ text: 'S-1', href: '/schools/1' }] } as unknown as PageRow;
  const [first, second] = rowKeysOf([row, row]);
  expect(first).not.toBe(second);
  expect(rowKeysOf([row])).toEqual([first]);
});

test('Planned, Target and Remaining all show on a 402-wide phone', () => {
  const columns = [{ label: 'Part of the plan', numeric: false }, ...['Planned', 'Target', 'Remaining', 'Share'].map((label) => ({ label, numeric: true }))];
  const rows = [{ cells: ['Visits', '12', 'None required', '3', '100%'].map((text) => ({ text })) }];
  const { widths, isClose } = leadRoom([300, 91, 122, 108, 76], columns, rows, 368);
  expect(isClose).toBe(true);
  expect(widths.slice(0, 4).reduce((sum, width) => sum + width, 0)).toBeLessThanOrEqual(368);
});
