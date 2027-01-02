import { create } from '@bufbuild/protobuf';
import { describe, expect, it } from 'vitest';

import { HomeShortcutSchema } from '@/gen/edify/screens/v1/home_pb';
import { NavItemSchema, NavSectionSchema } from '@/gen/edify/screens/v1/navigation_pb';
import { RouteLegSchema, RouteTotalsSchema, SavedFieldDaySchema, SchoolPinSchema } from '@/gen/edify/routes/v1/routes_pb';

import {
  askedDate,
  dayProblem,
  directionsOver,
  stillLeftOut,
  usualImpact,
  ROUTE_PLANNER_PATH,
  withRoutePlanner,
  withRouteShortcut,
  dayClock,
  directionsUrl,
  inAppDirectionsPath,
  fieldDayState,
  hoursMinutes,
  hrMin,
  km,
  leftOutOf,
  legFigures,
  measureLabel,
  pinTone,
  schoolsToRoute,
  totalFigures,
  withPlanChanges,
} from './routePlanner';
import type { SmartRouteResultData } from './routePlanner';

describe('route figures say what they are', () => {
  it('formats distance and time as the web and mobile designs write them', () => {
    expect(km(12450)).toBe('12.4 km');
    expect(hoursMinutes(8100)).toBe('2h 15min');
    expect(hoursMinutes(2040)).toBe('34 min');
    expect(hrMin(5100)).toBe('1 hr 25 min');
    expect(hrMin(1080)).toBe('18 min');
  });

  it('uses road figures only when measured, and totals by road only when every leg is road', () => {
    const road = create(RouteLegSchema, { roadAvailable: true, roadMeters: 8200n, roadSeconds: 900n, straightLineMeters: 6000n, estimateSeconds: 720n });
    expect(legFigures(road)).toEqual({ meters: 8200, seconds: 900, measure: 'road' });
    const straight = create(RouteLegSchema, { roadAvailable: false, straightLineMeters: 6000n, estimateSeconds: 720n });
    expect(legFigures(straight)).toEqual({ meters: 6000, seconds: 720, measure: 'straight_line' });
    const partial = create(RouteTotalsSchema, { roadComplete: false, roadMeters: 8200n, straightLineMeters: 14000n, estimateSeconds: 1680n });
    expect(totalFigures(partial)).toEqual({ meters: 14000, seconds: 1680, measure: 'straight_line' });
    expect(measureLabel('road')).toBe('Estimated road distance');
    expect(measureLabel('straight_line')).toBe('Straight-line distance');
  });
});

describe('Get Directions stays 100% inside Edify (zero external maps redirects)', () => {
  const stops = [
    create(SchoolPinSchema, { schoolId: '1', name: 'A', point: { lat: 0.3, lng: 32.7 } }),
    create(SchoolPinSchema, { schoolId: '2', name: 'B' }),
    create(SchoolPinSchema, { schoolId: '3', name: 'C', point: { lat: 0.4, lng: 32.8 } }),
  ];
  it('returns an internal Edify Smart Route navigation path with placed school IDs only', () => {
    const url = directionsUrl(stops)!;
    expect(url).toBe('/my-plan/smart-route?navigate=1%2C3');
    expect(url).not.toContain('google.com/maps');
    expect(url).not.toContain('maps.apple.com');
    expect(url).not.toContain('waze.com');
    expect(inAppDirectionsPath(stops, '2026-11-23')).toBe('/my-plan/smart-route?date=2026-11-23&navigate=1%2C3');
  });
  it('a day with no placed school has no directions', () => expect(directionsUrl([stops[1]!])).toBeNull());
});

describe('pins use the legend colours', () => {
  it('distinguishes planned, suggested, completed and other schools', () => {
    expect(pinTone(create(SchoolPinSchema, { status: 'planned' }))).toBe('planned');
    expect(pinTone(create(SchoolPinSchema, { status: 'completed' }))).toBe('completed');
    expect(pinTone(create(SchoolPinSchema, { status: 'planned' }), 'recommended')).toBe('suggested');
    expect(pinTone(create(SchoolPinSchema, { status: 'other' }))).toBe('other');
  });
});

describe('Save Plan and Start Field Day', () => {
  it('saves before starting, starts only on the day itself, and closes once ended', () => {
    expect(fieldDayState(undefined, '2026-11-18', '2026-11-18')).toEqual({ phase: 'unsaved', running: false, canSave: true, canStart: true });
    expect(fieldDayState(undefined, '2026-11-19', '2026-11-18')).toEqual({ phase: 'unsaved', running: false, canSave: true, canStart: false });
    const saved = create(SavedFieldDaySchema, { savedAt: '2026-11-18T05:00:00Z' });
    expect(fieldDayState(saved, '2026-11-18', '2026-11-18')).toEqual({ phase: 'saved', running: false, canSave: true, canStart: true });
    const started = create(SavedFieldDaySchema, { savedAt: '2026-11-18T05:00:00Z', startedAt: '2026-11-18T05:02:00Z' });
    expect(fieldDayState(started, '2026-11-18', '2026-11-18')).toEqual({ phase: 'started', running: true, canSave: false, canStart: false });
    const ended = create(SavedFieldDaySchema, { startedAt: '2026-11-18T05:02:00Z', endedAt: '2026-11-18T13:15:00Z' });
    expect(fieldDayState(ended, '2026-11-18', '2026-11-18')).toEqual({ phase: 'ended', running: false, canSave: false, canStart: false });
  });

  it('formats recorded times on the Kampala clock', () => {
    expect(dayClock('2026-11-18T05:02:00Z')).toBe('08:02');
    expect(dayClock('')).toBe('');
  });
});

describe('Smart Route Planner menu and home links', () => {
  it('places Smart Route Planner straight after My Plan for a planner role only', () => {
    const sections = [
      create(NavSectionSchema, {
        label: 'Daily',
        items: [create(NavItemSchema, { label: 'My Plan', url: '/my-plan' }), create(NavItemSchema, { label: 'Calendar', url: '/calendar' })],
      }),
    ];
    const forCceo = withRoutePlanner(sections, 'CCEO')[0]!.items.map((i) => i.url);
    expect(forCceo).toEqual(['/my-plan', ROUTE_PLANNER_PATH, '/calendar']);
    const forHr = withRoutePlanner(sections, 'HR')[0]!.items.map((i) => i.url);
    expect(forHr).toEqual(['/my-plan', '/calendar']);
  });

  it('switches Home Quick access from My Plan to Smart Route for planner roles', () => {
    const shortcuts = [create(HomeShortcutSchema, { label: 'My Plan', url: '/my-plan' })];
    expect(withRouteShortcut(shortcuts, 'CCEO')[0]).toMatchObject({ label: 'Smart Route', url: ROUTE_PLANNER_PATH });
    expect(withRouteShortcut(shortcuts, 'HR')[0]).toMatchObject({ label: 'My Plan', url: '/my-plan' });
  });
});

describe('a saved route and what it goes without', () => {
  const result = {
    stops: [{ school_id: 'a' }, { school_id: 'b' }],
    excluded: [
      { school_id: 'late', reason_code: 'exceeds_working_hours' },
      { school_id: 'off', reason_code: 'left_out' },
    ],
  } as unknown as SmartRouteResultData;

  it('routes the day again without the schools the person took off it', () => {
    expect(schoolsToRoute(result)).toEqual(['a', 'b', 'late']);
  });

  it('says why each planned school it knows of is not on the route', () => {
    expect(leftOutOf(result, ['a', 'removed'])).toEqual([
      { school_id: 'removed', reason_code: 'left_out' },
      { school_id: 'late', reason_code: 'exceeds_working_hours' },
      { school_id: 'off', reason_code: 'left_out' },
    ]);
  });

  it("takes My Plan's changes in: cancelled visits off, new ones on, once each", () => {
    expect(withPlanChanges(['a', 'b'], { gone_school_ids: ['a'], added_school_ids: ['b', 'c'] })).toEqual(['b', 'c']);
  });
});

describe('changing a route', () => {
  const result = {
    stops: [{ school_id: 'a', planned_activity_id: 'v1' }, { school_id: 'b' }],
    excluded: [{ school_id: 'c', reason_code: 'outside_hours' }, { school_id: 'd', reason_code: 'missing_gps' }],
  } as unknown as SmartRouteResultData;

  it('keeps every school it goes without listed', () => {
    expect(stillLeftOut(result, ['b', 'a', 'd']).map((x) => x.school_id)).toEqual(['c']);
    expect(stillLeftOut(result, ['a', 'b', 'c', 'd'])).toEqual([]);
    expect(stillLeftOut(null, ['a'])).toEqual([]);
  });
  it('lists a planned school taken off, not one that was never planned', () => {
    expect(stillLeftOut(result, ['b', 'd'], 'a')).toEqual([{ school_id: 'c', reason_code: 'outside_hours' }, { school_id: 'a', reason_code: 'left_out' }]);
    expect(stillLeftOut(result, ['a', 'd'], 'b').map((x) => x.school_id)).toEqual(['c']);
  });
});

describe('dayProblem', () => {
  it('refuses what the gateway refuses', () => {
    expect(dayProblem('08:00', '17:00', 60)).toBe('');
    expect(dayProblem('08:00', '09:00', 15)).toBe('');
    expect(dayProblem('17:00', '08:00', 60)).toMatch(/at least an hour/);
    expect(dayProblem('', '17:00', 60)).toMatch(/work start/);
    expect(dayProblem('08:00', '17:00', 100000)).toMatch(/between 15 and 240/);
    expect(dayProblem('08:00', '17:00', 0)).toMatch(/between 15 and 240/);
  });
});

describe('askedDate', () => {
  it('is a real day or nothing', () => {
    expect(askedDate('2026-12-29')).toBe('2026-12-29');
    for (const raw of ['', 'banana', '2026-13-45', '2026-02-30', '29/12/2026']) expect(askedDate(raw)).toBeNull();
  });
});

describe('usualImpact', () => {
  it('blocks a road only where the report says it is blocked', () => {
    expect(['road_closed', 'road_flooded', 'bridge_damaged'].map(usualImpact)).toEqual(['impassable', 'impassable', 'impassable']);
    expect(['poor_condition', 'under_construction', 'severe_congestion'].map(usualImpact)).toEqual(['delay', 'delay', 'delay']);
    expect(usualImpact('road_reopened')).toBe('advisory');
  });
});

describe('directionsOver', () => {
  const stop = (id: string, status = 'planned') => ({ school_id: id, school_name: `School ${id}`, status, point: { lat: 1, lng: Number(id) } }) as SmartRouteResultData['stops'][number];
  const stops = [stop('1'), stop('2'), stop('3'), stop('4', 'completed')];

  it('covers the whole route before the day starts', () => {
    expect(directionsOver(stops, [], false)).toEqual({ ids: ['1', '2', '3', '4'], from: null });
  });
  it('goes on from the last school reached', () => {
    const reached = [{ schoolId: '2', arrivedAt: '2026-12-29T07:00:00Z' }, { schoolId: '1', arrivedAt: '2026-12-29T05:00:00Z' }, { schoolId: '3', arrivedAt: '' }];
    expect(directionsOver(stops, reached, true)).toEqual({ ids: ['3'], from: { point: { lat: 1, lng: 2 }, label: 'School 2' } });
    expect(directionsOver(stops, [], true)).toEqual({ ids: ['1', '2', '3'], from: null });
  });
});
