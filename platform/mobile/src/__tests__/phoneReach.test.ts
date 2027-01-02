import { create, fromJson } from '@bufbuild/protobuf';
import type { JsonValue } from '@bufbuild/protobuf';

import { PageRowSchema } from '../gen/edify/screens/v1/page_pb';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import { anchorIndex } from '../ui/page/pageAnchor';
import { anchorOf, keepAnchor, planningDrawerOf } from '../ui/page/pageLinks';
import { nameActions } from '../ui/page/rowName';

const blocksOf = (...blocks: JsonValue[]) => fromJson(GetPageResponseSchema, { blocks }).blocks;
const verify = { key: 'menu', label: 'Verify', enabled: true, href: '/pl/review-queue/a1/drawer', drawer: true };

describe('the part of a page a link names', () => {
  test('Home’s Verify leads to the completed work waiting', () => {
    const anchor = anchorOf('/dashboard?fy=2027&pm=view%3Dexecution%26fy%3D2027#completion-reviews');
    const blocks = blocksOf({ strip: { title: 'Execution' } }, { panel: { title: 'Waiting on you' } }, { table: {} });
    expect(anchorIndex(blocks, anchor)).toBe(1);
    expect(anchorIndex(blocks.slice(0, 1), anchor)).toBe(-1);
  });

  test('an address that only leads on keeps the part it named', () => {
    expect(keepAnchor('/dashboard?view=execution#planning-monitor', 'completion-reviews')).toBe('/dashboard?view=execution#completion-reviews');
    expect(keepAnchor('/dashboard?view=execution#planning-monitor', '')).toBe('/dashboard?view=execution#planning-monitor');
  });

  test('a drawer in the address is not a part of the page', () => {
    expect(anchorOf('/planning#drawer=%2Fplanning%2Fx')).toBe('');
    expect(anchorOf('/dashboard')).toBe('');
    expect(anchorIndex(blocksOf({ panel: { title: '' } }), '')).toBe(-1);
  });
});

describe('planningDrawerOf', () => {
  test('a core school’s other activity is that school’s own form', () => {
    expect(planningDrawerOf('/planning/schedule-modal?school_id=UG-1%2F2')).toEqual({ schoolId: 'UG-1/2', kind: 'schedule' });
    expect(planningDrawerOf('/planning/assign-partner-modal?school_id=9')).toEqual({ schoolId: '9', kind: 'assign' });
  });

  test('the same form without a school is the group’s', () => {
    expect(planningDrawerOf('/planning/schedule-modal')).toBeNull();
    expect(planningDrawerOf('/planning?school_id=9')).toBeNull();
    expect(planningDrawerOf('')).toBeNull();
  });
});

describe('nameActions', () => {
  test('a name that leads nowhere offers the row’s actions', () => {
    const row = create(PageRowSchema, { cells: [{ text: 'Paul N.' }, { text: 'Visit' }, { actions: [verify] }] });
    expect(nameActions(row)?.index).toBe(0);
    expect(nameActions(row)?.actions.map((action) => action.label)).toEqual(['Verify']);
  });

  test('a row with a link, with details or without actions keeps its own way', () => {
    expect(nameActions(create(PageRowSchema, { cells: [{ text: 'Paul N.', href: '/staff/1' }, { actions: [verify] }] }))).toBeNull();
    expect(nameActions(create(PageRowSchema, { cells: [{ text: 'Paul N.' }, { actions: [verify] }], detailsHref: '/x' }))).toBeNull();
    expect(nameActions(create(PageRowSchema, { cells: [{ text: 'Nothing is waiting on you' }] }))).toBeNull();
  });
});
