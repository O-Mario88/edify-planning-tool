import { describe, expect, it } from 'vitest';

import {
  addToProjectDrawer,
  addToProjectOf,
  choicesFor,
  clearedBy,
  downloadHref,
  drawerLinksOf,
  drawerTableOf,
  hasRows,
  inRows,
  initialValues,
  isDrawerPath,
  isExportDrawer,
  isShown,
  missingField,
  planningDrawerOf,
  redrawPath,
  redrawnValues,
  safeRedirect,
  savedWords,
  schoolDrawerOf,
  suggests,
  ticked,
  valuesToSend,
  withHiddenReset,
  withTicked,
  withTickedKept,
} from './drawerLogic';
import type { DrawerJson } from './drawerLogic';

describe('downloadHref', () => {
  it("puts a download form's values in its key's query, the empty ones kept", () => {
    expect(downloadHref('/ia/impact-report/download', { project: 'p 1', fy: '2026', period_start: '' })).toBe(
      '/ia/impact-report/download?project=p+1&fy=2026&period_start=',
    );
    expect(downloadHref('/ia/impact-report/download', {})).toBe('/ia/impact-report/download');
  });
});

describe('planningDrawerOf', () => {
  it('reads the school and the kind from a planning drawer path', () => {
    expect(planningDrawerOf('/planning/schedule-modal?school_id=1000')).toEqual({ school: '1000', kind: 'schedule', project: '' });
    expect(planningDrawerOf('/planning/assign-partner-modal?school_id=1546')).toEqual({ school: '1546', kind: 'assign', project: '' });
  });

  it('keeps the Special Project the visit is planned under', () => {
    expect(planningDrawerOf('/planning/schedule-modal?school_id=1000&project_id=p1')).toEqual({ school: '1000', kind: 'schedule', project: 'p1' });
  });

  it('is nothing for any other path, or one with no school', () => {
    expect(planningDrawerOf('/planning/schedule-modal')).toBeNull();
    expect(planningDrawerOf('/core-schools/assign-partner?school_id=1546')).toBeNull();
  });
});

describe('addToProjectOf', () => {
  it('reads the school from an Add to Project path', () => {
    expect(addToProjectOf('/schools/cmw9/assign-to-project')).toBe('cmw9');
  });

  it('is nothing for another school action', () => {
    expect(addToProjectOf('/schools/cmw9/edit-drawer')).toBeNull();
    expect(addToProjectOf('/schools/cmw9/assign-to-project/extra')).toBeNull();
  });
});

describe('addToProjectDrawer', () => {
  const form = {
    title: 'Assign Hill Primary to project',
    projects: [
      { value: 'p1', label: 'Alumni' },
      { value: 'p2', label: 'Full Project', reason: 'This project has no places left.' },
    ],
    supportTypes: [{ value: 'staff', label: 'Staff-led support' }],
    coordinators: [{ value: 'u1', label: 'A Coordinator' }],
    focusAreas: [{ value: 'leadership', label: 'Leadership' }],
  };

  it('asks for a project and offers the form the gateway answered', () => {
    const out = addToProjectDrawer(form);
    expect(out.title).toBe('Assign Hill Primary to project');
    expect(out.submitLabel).toBe('Assign to project');
    expect(out.canSubmit).toBe(true);
    const names = (out.items ?? []).flatMap((item) => (item.field?.name ? [item.field.name] : []));
    expect(names).toEqual(['project_id', 'project_type', 'participation_type', 'coordinator_id', 'support_area', 'start_date', 'notes']);
    expect(out.items?.find((item) => item.field?.name === 'project_id')?.field?.required).toBe(true);
  });

  it('keeps a full project on the list, greyed with its reason', () => {
    const project = addToProjectDrawer(form).items?.find((item) => item.field?.name === 'project_id')?.field;
    const full = project?.options?.find((option) => option.value === 'p2');
    expect(full?.disabled).toBe(true);
    expect(full?.label).toContain('This project has no places left.');
  });

  it('leads to the EdTech programs only for those who may add there', () => {
    expect(addToProjectDrawer(form, 's1').items?.[0]?.block).toBeUndefined();
    const first = addToProjectDrawer({ ...form, programForm: '/edtech/programs/add' }, 's1').items?.[0];
    expect(drawerLinksOf(first ?? {})?.[0]?.href).toBe('/edtech/programs/add?school_ids=s1');
  });

  it('cannot be submitted when no project can be chosen, and says why', () => {
    const out = addToProjectDrawer({ ...form, projects: [], emptyNotice: 'No project is open for enrolment.' });
    expect(out.canSubmit).toBe(false);
    expect(out.items?.[0]?.note?.text).toBe('No project is open for enrolment.');
  });
});

const drawer: DrawerJson = {
  items: [
    { field: { name: 'mode', value: 'visit', required: true, label: 'Mode' } },
    { field: { name: 'district', reloadsPath: '/schools/sub-counties', reloadsTarget: 'sub_county', value: 'd1' } },
    { field: { name: 'sub_county', value: 's1', label: 'Sub-county' } },
    { field: { name: 'parish', groupBy: 'sub_county', value: 'p1' } },
    { field: { name: 'reason', required: true, label: 'Reason', showWhen: [{ field: 'mode', values: ['cancel'] }] } },
    { field: { name: 'locked', required: true, readOnly: true, label: 'Locked' } },
  ],
};

describe('drawer logic', () => {
  it('reads the fields and their values', () => {
    expect(initialValues(drawer).district).toBe('d1');
  });

  it('shows a part only while its condition holds', () => {
    expect(isShown([{ field: 'mode', values: ['cancel'] }], { mode: 'visit' })).toBe(false);
    expect(isShown([{ field: 'mode', values: ['cancel'] }], { mode: 'cancel' })).toBe(true);
    expect(isShown(undefined, {})).toBe(true);
  });

  it('empties what a change reloads, and what hangs from that', () => {
    expect(clearedBy(drawer, 'district')).toEqual(['sub_county', 'parish']);
  });

  it('puts a field back to how the form opened once it is hidden', () => {
    const conditional: DrawerJson = {
      items: [
        { field: { name: 'purpose', kind: 'select', value: '' } },
        { field: { name: 'course', kind: 'select', value: '', showWhen: [{ field: 'purpose', values: ['training'] }] } },
        { field: { name: 'focus', kind: 'select', value: 'leadership', showWhen: [{ field: 'purpose', values: ['donor'] }] } },
        { field: { name: 'topic', kind: 'select', value: '', showWhen: [{ field: 'course', values: ['c1'] }] } },
      ],
    };
    expect(withHiddenReset(conditional, { purpose: 'donor', course: 'c1', focus: 'enrolment', topic: 'x' })).toEqual({
      purpose: 'donor',
      course: '',
      focus: 'enrolment',
      topic: '',
    });
    expect(withHiddenReset(conditional, { purpose: 'training', course: 'c1', focus: 'enrolment', topic: 'x' })).toEqual({
      purpose: 'training',
      course: 'c1',
      focus: 'leadership',
      topic: 'x',
    });
  });

  it('reads the links a drawer offers, and a choice that cannot be taken', () => {
    const links = drawerLinksOf({
      block: { panel: { items: [{ links: { links: [{ text: 'Schedule', caption: 'Core visit', href: '/core-schools/schedule-visit?school_id=1', drawer: true }, { text: 'Schedule', caption: 'complete' }] } }] } },
    });
    expect(links).toHaveLength(2);
    expect(links[0]?.href).toBe('/core-schools/schedule-visit?school_id=1');
    expect(links[1]?.href).toBeUndefined();
    expect(drawerTableOf({ block: { table: { columns: [] } } } as never)).toEqual({ columns: [] });
    expect(drawerTableOf({ text: 'plain' })).toBeUndefined();
    expect(drawerLinksOf({ text: 'plain' })).toEqual([]);
  });

  it('does not send a hidden field', () => {
    expect(valuesToSend(drawer, { mode: 'visit', reason: 'x' })).not.toHaveProperty('reason');
    expect(valuesToSend(drawer, { mode: 'cancel', reason: 'x' }).reason).toBe('x');
  });

  it('stops on a shown required field left empty, never on a hidden or read-only one', () => {
    expect(missingField(drawer, { mode: 'visit' })).toBe('');
    expect(missingField(drawer, { mode: 'cancel', reason: ' ' })).toBe('Reason');
    expect(missingField(drawer, { mode: '' })).toBe('Mode');
  });

  it('offers only the choices of the field it is grouped by', () => {
    const field = { name: 'parish', groupBy: 'sub_county', options: [{ value: '', label: 'Select' }, { value: 'a', group: 's1' }, { value: 'b', group: 's2' }] };
    expect(choicesFor(field, { sub_county: 's1' }, {}).map((choice) => choice.value)).toEqual(['', 'a']);
    expect(choicesFor(field, { sub_county: 's1' }, { parish: [{ value: 'z' }] }).map((choice) => choice.value)).toEqual(['z']);
  });

  it('keeps a checklist in the list order', () => {
    const choices = [{ value: 'a' }, { value: 'b' }, { value: 'c' }];
    expect(withTicked('c', choices, 'a', true)).toBe('a,c');
    expect(ticked(withTicked('a,c', choices, 'a', false))).toEqual(['c']);
  });

  it('sends a school’s own drawers to their service', () => {
    expect(schoolDrawerOf('/schools/Browser%20test%203/edit-drawer')).toEqual({ schoolId: 'Browser test 3', kind: 'edit' });
    expect(schoolDrawerOf('/schools/s1/edit-drawer')).toEqual({ schoolId: 's1', kind: 'edit' });
    expect(schoolDrawerOf('/schools/1546/close-drawer')).toEqual({ schoolId: '1546', kind: 'close' });
    expect(schoolDrawerOf('/schools/s1/ssa-entry')).toEqual({ schoolId: 's1', kind: 'ssa-entry' });
    expect(schoolDrawerOf('/clusters/c1/edit-drawer')).toBeNull();
  });

  it('opens only this site’s own paths and redirects only within it', () => {
    expect(isDrawerPath('/schools/s1/edit-drawer')).toBe(true);
    expect(isDrawerPath('/core-schools/assign-partner?school_id=1546')).toBe(true);
    expect(isDrawerPath('/schools/Browser%20test%203/transfer-owner?return=%2Fschools')).toBe(true);
    for (const bad of ['//evil.test/x', 'https://evil.test', '/a/../b', '/a/%2e%2e/b', '/a%2Fb', '/a%5Cb', '/a%0Ab', 'javascript:alert(1)']) expect(isDrawerPath(bad)).toBe(false);
    expect(safeRedirect('/my-plan')).toBe('/my-plan');
    for (const bad of ['//evil.test', 'https://evil.test', '/\\evil.test']) expect(safeRedirect(bad)).toBe('');
  });
});

describe('a search over a checklist', () => {
  const drawer = { items: [{ field: { name: 'schools', kind: 'checklist', options: [{ value: 'a', label: 'A' }, { value: 'b', label: 'B' }] } }, { field: { name: 'one', kind: 'select' } }] };

  it('keeps what is ticked ahead of what it found', () => {
    expect(withTickedKept(drawer, 'schools', { schools: 'b' }, {}, [{ value: 'c' }, { value: 'b' }]).map((choice) => choice.value)).toEqual(['b', 'c']);
  });

  it('replaces the choices of a field that is not a checklist', () => {
    expect(withTickedKept(drawer, 'one', { one: 'b' }, {}, [{ value: 'c' }])).toEqual([{ value: 'c' }]);
  });
});

describe('a drawer drawn again for a choice', () => {
  const period = { name: 'period_kind', kind: 'select', value: 'month', reloadsPath: '/invoice?lot=7', options: [{ value: 'month' }, { value: 'week' }] };
  const anchor = { name: 'anchor', kind: 'date', value: '2026-12-01', reloadsPath: '/invoice?lot=7' };
  const before = { items: [{ field: period }, { field: anchor }, { field: { name: 'note', kind: 'text' } }, { field: { name: 'item', kind: 'select', value: 'a', options: [{ value: 'a' }, { value: 'b' }] } }] };

  it('asks for the drawer with every choice that shapes it', () => {
    expect(redrawPath(before, period, { period_kind: 'week', anchor: '2026-12-01', note: 'x' })).toBe('/invoice?lot=7&period_kind=week&anchor=2026-12-01');
  });

  it('leaves a field that reloads another, or looks its own suggestions up', () => {
    expect(redrawPath(before, { name: 'district', kind: 'select', reloadsPath: '/subs', reloadsTarget: 'sub' }, {})).toBe('');
    const school = { name: 'school_id', kind: 'text', reloadsPath: '/schools' };
    expect(redrawPath(before, school, {})).toBe('');
    expect(suggests(school)).toBe(true);
    expect(suggests(period)).toBe(false);
  });

  it('keeps what was entered where it can still be chosen, and takes the new defaults elsewhere', () => {
    const after = { items: [{ field: { ...period, value: 'week' } }, { field: { ...anchor, value: '2026-12-07' } }, { field: { name: 'note', kind: 'text' } }, { field: { name: 'item', kind: 'select', value: 'c', options: [{ value: 'c' }] } }] };
    expect(redrawnValues(before, after, { period_kind: 'week', anchor: '2026-12-01', note: 'Typed', item: 'b' })).toEqual({ period_kind: 'week', anchor: '2026-12-07', note: 'Typed', item: 'c' });
  });
});

describe('what follows a save', () => {
  it('says the page is saved without asking for a refresh the page does itself', () => {
    expect(savedWords('Saved. Press Refresh to see it on the page. ×')).toBe('Saved.');
    expect(savedWords('')).toBe('Saved.');
    expect(savedWords('Week of 28 Dec prepared: 9 visits to review.')).toBe('Week of 28 Dec prepared: 9 visits to review.');
  });

  it('knows a form that asks for a file', () => {
    expect(isExportDrawer('/my-plan/export-drawer?fy=2027')).toBe(true);
    expect(isExportDrawer('/my-plan/a1/edit-drawer')).toBe(false);
  });
});

describe('fields side by side', () => {
  it('keeps the fields of one row together and everything else apart', () => {
    const items = [{ text: 'Read these off the platform.' }, { field: { name: 'a1', row: 'A' } }, { field: { name: 'a2', row: 'A' } }, { field: { name: 'b1', row: 'B' } }, { field: { name: 'note' } }, { field: { name: 'more' } }];
    expect(inRows(items).map((group) => [group.row, group.items.length])).toEqual([['', 1], ['A', 2], ['B', 1], ['', 1], ['', 1]]);
    expect(hasRows(items)).toBe(true);
    expect(hasRows([{ field: { name: 'note' } }])).toBe(false);
    expect(hasRows(undefined)).toBe(false);
  });
});
