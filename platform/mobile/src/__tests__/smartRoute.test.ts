import { progressOf } from '../screens/route/navigation';
import { USUAL_DAY, dayProblem, directionsOver, itineraryOf, moved, optimizeRequest, saveRequest, schoolsAsOrdered, schoolsToRoute, settingsOf, timeChoices, usualImpact, visitChoices, withPlanChanges } from '../screens/route/smartRoute';
import type { SmartDay, SmartResult, SmartStop } from '../screens/route/smartRoute';

const stop = (id: string, order: number, more: Partial<SmartStop> = {}): SmartStop => ({
  order, school_id: id, school_code: `C${id}`, school_name: `School ${id}`, district: '', cluster: '', category: '', planned_activity_id: `v${id}`, status: 'planned', kind: 'planned', point: { lat: order, lng: 32 },
  location_status: 'recorded', location_version: 0, arrival: '08:30', departure: '09:30', visit_minutes: 60, locked: false, from_label: '', road_available: true, road_meters: 1000.4, road_seconds: 90, straight_line_meters: 800, ...more,
});
const out = (id: string, reason_code: string) => ({ school_id: id, school_code: '', school_name: `School ${id}`, district: '', location_status: 'missing', reason_code, reason: reason_code });
const result: SmartResult = {
  mode: 'balanced', is_recommended: true, recommendation_note: '', transport_mode: 'DRIVE', work_start: '08:00', work_end: '17:00', stops: [stop('a', 1), stop('b', 2, { conflict: 'too late' })],
  excluded: [out('c', 'outside_hours'), out('d', 'missing_gps'), out('e', 'left_out')], path: [{ lat: 1, lng: 32 }, { lat: 2, lng: 32 }], path_is_road: true, return_conflict: 'Back too late',
  totals: { road_complete: true, road_meters: 2000, road_seconds: 180, straight_line_meters: 1600, visit_minutes: 120, field_minutes: 140 }, alternatives: [], road_alerts: [], warnings: [], input_hash: 'h',
};
const office = { lat: 0.3136, lng: 32.5811 };

describe("the day's route on the phone", () => {
  it('draws the gateway’s answer without changing a figure', () => {
    const it = itineraryOf(result);
    expect(it.stops.map((s) => [s.order, s.school?.schoolId, Number(s.leg?.roadMeters)])).toEqual([[1, 'a', 1000], [2, 'b', 1000]]);
    expect(it.stops[0]!.leg!.path).toHaveLength(2);
    expect(it.conflicts).toEqual(['School b: too late', 'Back too late']);
    expect(it.unplaced.map((p) => p.schoolId)).toEqual(['d']);
    expect([it.totals?.selected, it.totals?.feasible]).toEqual([2, 1]);
  });

  it('opens a saved route with what it was saved with, and any other day as usual', () => {
    const day: SmartDay = {
      result, reopened: true, road_conditions: null, may_review_roads: false,
      saved_plan: { transport_mode: 'TWO_WHEELER', start: office, start_label: 'Office', end: office, settings: { work_start: '07:30', work_end: '18:00', visit_minutes: 45, locked_school_ids: ['a'] } },
    };
    expect(settingsOf(day)).toMatchObject({ transport: 'TWO_WHEELER', start: 'office', returnToStart: true, workStart: '07:30', workEnd: '18:00', visitMinutes: 45 });
    expect(settingsOf({ ...day, saved_plan: { ...day.saved_plan!, start: { lat: 1, lng: 33 }, start_label: '' } })).toMatchObject({ start: 'saved', startLabel: 'Saved starting point' });
    expect(settingsOf({ ...day, reopened: false })).toBe(USUAL_DAY);
  });

  it('keeps every school it goes without listed when the order changes', () => {
    const ids = schoolsAsOrdered(result, moved(['a', 'b'], 'b', -1));
    expect(ids).toEqual(['b', 'a', 'd']);
    const asked = optimizeRequest('2026-12-29', USUAL_DAY, ids, new Set(['a']), result, { mode: 'as_given' });
    expect(asked).toMatchObject({ mode: 'as_given', school_ids: ids, locked_school_ids: ['a'], start: null, end: null });
    expect(asked.left_out.map((x) => x.school_id)).toEqual(['c', 'e']);
    expect(moved(['a', 'b'], 'a', -1)).toEqual(['a', 'b']);
  });

  it('lists a school taken off, and leaves out one gone from the plan', () => {
    const ids = schoolsToRoute(result).filter((id) => id !== 'a');
    expect(ids).toEqual(['b', 'c', 'd']);
    expect(optimizeRequest('d', USUAL_DAY, ids, new Set(), result, { takenOff: 'a' }).left_out).toEqual([{ school_id: 'e', reason_code: 'left_out' }, { school_id: 'a', reason_code: 'left_out' }]);
    const check = { plan_changes: ['x'], added_school_ids: ['n'], gone_school_ids: ['c'] };
    const after = withPlanChanges(schoolsToRoute(result), check);
    expect(after).toEqual(['a', 'b', 'd', 'n']);
    expect(optimizeRequest('d', USUAL_DAY, after, new Set(), result, { gone: ['c'] }).left_out.map((x) => x.school_id)).toEqual(['e']);
  });

  it('saves the start, the way back and what was left out', () => {
    const settings = { ...USUAL_DAY, start: 'office' as const, startPoint: office, startLabel: 'Office', returnToStart: true };
    const kept = saveRequest('2026-12-29', settings, new Set(['b']), result, ['a', 'b', 'c', 'z']);
    expect(kept).toMatchObject({ start: office, end: office, end_label: 'Office', visit_length_minutes: 60, locked_school_ids: ['b'], optimization_mode: 'balanced' });
    expect(kept.left_out).toEqual([{ school_id: 'c', reason_code: 'outside_hours' }, { school_id: 'z', reason_code: 'left_out' }, { school_id: 'd', reason_code: 'missing_gps' }, { school_id: 'e', reason_code: 'left_out' }]);
    expect(saveRequest('d', { ...settings, start: 'first_school' }, new Set(), result, []).end).toBeNull();
  });

  it('gives directions over what is still ahead', () => {
    expect(directionsOver(result.stops, [], false).ids).toEqual(['a', 'b']);
    expect(directionsOver(result.stops, [{ schoolId: 'a', arrivedAt: '2026-12-29T05:00:00Z' }], true)).toEqual({ ids: ['b'], from: { point: { lat: 1, lng: 32 }, label: 'School a' } });
  });

  it('offers only hours and lengths that can be planned', () => {
    expect(dayProblem({ workStart: '08:00', workEnd: '09:00' })).toBe('');
    expect(dayProblem({ workStart: '17:00', workEnd: '08:00' })).toMatch(/at least an hour/);
    expect(timeChoices('07:45').map((c) => c.value).slice(5, 8)).toEqual(['07:30', '07:45', '08:00']);
    expect(visitChoices(50).map((c) => c.value)).toContain('50');
    expect([usualImpact('road_flooded'), usualImpact('poor_condition'), usualImpact('road_reopened')]).toEqual(['impassable', 'delay', 'advisory']);
  });

  it('moves to the next turn as the phone moves', () => {
    const path = [{ lat: 0, lng: 32 }, { lat: 0.02, lng: 32 }, { lat: 0.02, lng: 32.02 }];
    const legs = [[{ distance_meters: 2226 }, { distance_meters: 2226 }, { distance_meters: 0 }]];
    expect(progressOf(path, legs, { lat: 0, lng: 32 })).toMatchObject({ step: 0 });
    expect(progressOf(path, legs, { lat: 0.01, lng: 32 })).toMatchObject({ step: 1 });
    expect(progressOf(path, legs, { lat: 0.02, lng: 32.01 })).toMatchObject({ step: 2 });
  });
});
