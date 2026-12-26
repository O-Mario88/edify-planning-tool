import { create } from '@bufbuild/protobuf';

import { PageLinkTabSchema } from '../gen/edify/screens/v1/page_pb';
import { asksForFile, drawerOf, isDrawerOnly, isShownFor, onwardFrom, railTabs, schoolOf, selectionPath, webPageFor } from '../ui/page/pageLinks';

const tab = (label: string, active = false) => create(PageLinkTabSchema, { label, href: `?period=${label}`, active });

describe('railTabs', () => {
  it('shows the open one alone where two would be cut', () => {
    const tabs = [{ ...tab('client'), label: 'Client Schools' }, { ...tab('core', true), label: 'Core Schools' }, tab('all')];
    expect(railTabs(tabs, 180).shown.map((t) => t.label)).toEqual(['Core Schools']);
    expect(railTabs(tabs, 250).shown).toHaveLength(2);
  });


  test('a phone shows the first tab and the open one, the rest under More', () => {
    const { shown, rest } = railTabs([tab('week'), tab('month'), tab('quarter'), tab('fy', true)]);

    expect(shown.map((t) => t.label)).toEqual(['week', 'fy']);
    expect(rest.map((t) => t.label)).toEqual(['month', 'quarter']);
  });

  test('with the first tab open, the second shows beside it', () => {
    const { shown } = railTabs([tab('week', true), tab('month'), tab('quarter')]);

    expect(shown.map((t) => t.label)).toEqual(['week', 'month']);
  });
});

describe('isDrawerOnly', () => {
  test('a priority of My Targets opens over the page, not in the browser', () => {
    expect(isDrawerOnly('/my-targets/area-drawer')).toBe(true);
    expect(isDrawerOnly('/my-professional-development/request')).toBe(true);
    expect(isDrawerOnly('/my-targets')).toBe(false);
  });
});

describe('webPageFor', () => {
  test("an activity's drawer opens its activity page on the web", () => {
    expect(webPageFor('/my-plan/a1/complete-drawer')).toBe('/my-plan/a1');
    expect(webPageFor('/activities/a1/start')).toBe('/my-plan/a1');
    expect(webPageFor('/my-plan/a1')).toBe('/my-plan/a1');
  });

  test('the export drawer and a planning modal open My Plan itself', () => {
    expect(webPageFor('/my-plan/export-drawer?fy=2026')).toBe('/my-plan?fy=2026');
    expect(webPageFor('/planning/schedule-modal?cluster_id=c1&action=training')).toBe('/my-plan?cluster_id=c1');
    expect(webPageFor('/planning/schedule-modal?action=training&cluster_id=c1')).toBe('/my-plan?cluster_id=c1');
    expect(webPageFor('/planning/schedule-modal?action=meeting')).toBe('/my-plan');
  });
});

describe('isShownFor', () => {
  test("a row shows while each chip is on all or on the row's own value", () => {
    const row = { cat: 'Finance', prio: 'high' };

    expect(isShownFor(row, { cat: 'all', prio: 'all' })).toBe(true);
    expect(isShownFor(row, { cat: 'Finance', prio: 'all' })).toBe(true);
    expect(isShownFor(row, { cat: 'SSA', prio: 'all' })).toBe(false);
    expect(isShownFor(row, { cat: 'Finance', prio: 'low' })).toBe(false);
  });

  test('a row with no key for a chip is not hidden by it', () => {
    expect(isShownFor({}, { cat: 'SSA' })).toBe(true);
  });
});

describe('selectionPath', () => {
  test("opens the bar's drawer with every ticked row in one value", () => {
    const cancel = { href: '/activity-selection/cancel', param: 'ids' };
    expect(selectionPath(cancel, ['a1', 'a2'])).toBe('/activity-selection/cancel?ids=a1,a2');
  });

  test('sends a list of schools the same way, for the feed to send one per school', () => {
    const assign = { href: '/planning/bulk-assign-partner-drawer', param: 'school_ids' };
    expect(selectionPath(assign, ['1693'])).toBe('/planning/bulk-assign-partner-drawer?school_ids=1693');
  });
});

describe('schoolOf', () => {
  test('is a school profile, never the closed register or the file upload', () => {
    expect(schoolOf('/schools/abc')).toBe('abc');
    expect(schoolOf('/schools/closed')).toBe('');
    expect(schoolOf('/schools/upload')).toBe('');
    expect(schoolOf('/schools/upload/b1/preview')).toBe('');
  });
});

describe('onwardFrom', () => {
  test("goes on to a file's preview, and stays when the save names its own page", () => {
    expect(onwardFrom('/schools/upload', '/schools/upload/b1/preview')).toBe('/schools/upload/b1/preview');
    expect(onwardFrom('/ssa/upload/', '/ssa/upload')).toBe('');
    expect(onwardFrom('/pulse/p1', '')).toBe('');
    expect(onwardFrom('/uploads/bulk-completion/visit', '/uploads/bulk-completion/visit?period=range')).toBe('/uploads/bulk-completion/visit?period=range');
  });
});

describe('a link that asks for a file', () => {
  const asks = (href: string) => asksForFile(new URL(href, 'http://edify.local').searchParams);
  it.each(['/dashboard?export=xlsx', '/my-plan?fy=2027&export=csv', '/performance-conversation/r1/document/mid_year?format=docx'])('%s opens on the web', (href) => {
    expect(asks(href)).toBe(true);
  });
  it.each(['/dashboard?view=talent', '/my-plan?export=', '/reports?format=summary'])('%s is a page', (href) => {
    expect(asks(href)).toBe(false);
  });
});

it('opens the record a link names on top of its page', () => {
  expect(drawerOf('/team/coaching#drawer=%2Fteam%2Fcoaching%2Fnew%3Fcceo%3Dx1')).toBe('/team/coaching/new?cceo=x1');
  expect(drawerOf('/team/coaching?open=1')).toBe('');
  expect(drawerOf('/team/coaching#drawer=%2F%2Fevil.example')).toBe('');
  expect(drawerOf('/team/coaching#drawer=%E0%A4%A')).toBe('');
});
