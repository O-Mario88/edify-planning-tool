/**
 * The day's route as the gateway's Smart Route addresses answer it: the same
 * ones the website asks, so a day reads the same on both. This file holds the
 * settings a route is worked out with, what is sent and how an answer is
 * drawn; every figure is the gateway's.
 */
import { create } from '@bufbuild/protobuf';

import { home } from '../../config/homeCountry';
import { ItinerarySchema, SchoolPinSchema } from '../../gen/edify/routes/v1/routes_pb';
import type { Itinerary } from '../../gen/edify/routes/v1/routes_pb';

export const SMART_ROUTE = '/api/v1/smart-route';

export interface LatLng {
  lat: number;
  lng: number;
}

export type RouteMode = 'balanced' | 'fastest' | 'shortest' | 'max_schools' | 'priority_schools' | 'as_given';
export type Transport = 'DRIVE' | 'TWO_WHEELER';

export const MODES: readonly { value: RouteMode; label: string }[] = [
  { value: 'balanced', label: 'Balanced route' },
  { value: 'fastest', label: 'Fastest route' },
  { value: 'shortest', label: 'Shortest route' },
  { value: 'max_schools', label: 'Most schools' },
  { value: 'priority_schools', label: 'Priority schools first' },
];

export const TRANSPORTS: readonly { value: Transport; label: string }[] = [
  { value: 'DRIVE', label: 'Car' },
  { value: 'TWO_WHEELER', label: 'Motorcycle' },
];

export interface SmartStop {
  order: number;
  school_id: string;
  school_code: string;
  school_name: string;
  district: string;
  cluster: string;
  category: string;
  planned_activity_id?: string;
  status: string;
  kind: string;
  point?: LatLng;
  entrance?: LatLng;
  location_status: string;
  location_version: number;
  arrival: string;
  departure: string;
  visit_minutes: number;
  locked: boolean;
  from_label: string;
  road_available: boolean;
  road_status?: string;
  road_meters: number;
  road_seconds: number;
  straight_line_meters: number;
  conflict?: string;
}

export interface LeftOutSchool {
  school_id: string;
  school_code: string;
  school_name: string;
  district: string;
  planned_activity_id?: string;
  location_status: string;
  reason_code: string;
  reason: string;
}

export interface RoadReport {
  id: string;
  road_name: string;
  category: string;
  verification_status: string;
  impact_level: string;
  notes?: string;
  reported_by_name?: string;
  reported_at: string;
  expires_at: string;
  applicability_note?: string;
}

export interface SmartResult {
  mode: RouteMode;
  is_recommended: boolean;
  recommendation_note: string;
  transport_mode: string;
  start?: LatLng;
  start_label?: string;
  end?: LatLng;
  end_label?: string;
  work_start: string;
  work_end: string;
  stops: SmartStop[];
  excluded: LeftOutSchool[];
  path: LatLng[];
  path_is_road: boolean;
  return_leg_meters?: number;
  return_leg_seconds?: number;
  return_arrival?: string;
  return_conflict?: string;
  transport_note?: string;
  totals: { road_complete: boolean; road_meters: number; road_seconds: number; straight_line_meters: number; visit_minutes: number; field_minutes: number };
  alternatives: unknown[];
  road_alerts: RoadReport[];
  warnings: string[];
  input_hash: string;
}

export interface SmartDay {
  result: SmartResult;
  saved_plan: {
    transport_mode: string;
    start?: LatLng;
    start_label: string;
    end?: LatLng;
    settings?: { work_start: string; work_end: string; visit_minutes: number; locked_school_ids: string[] | null };
  } | null;
  /** The route is the saved one, in its saved order. */
  reopened: boolean;
  road_conditions: RoadReport[] | null;
  may_review_roads: boolean;
}

/** Whether a saved route is still what My Plan says. */
export interface PlanCheck {
  plan_changes: string[] | null;
  added_school_ids: string[] | null;
  gone_school_ids: string[] | null;
}

export type StartChoice = 'first_school' | 'office' | 'gps' | 'saved';

/** What a day's route is worked out with. */
export interface DaySettings {
  readonly mode: RouteMode;
  readonly transport: Transport;
  readonly start: StartChoice;
  /** Where the day starts, for every choice but the first school. */
  readonly startPoint: LatLng | null;
  readonly startLabel: string;
  readonly returnToStart: boolean;
  readonly workStart: string;
  readonly workEnd: string;
  readonly visitMinutes: number;
}

export const USUAL_DAY: DaySettings = {
  mode: 'balanced', transport: 'DRIVE', start: 'first_school', startPoint: null, startLabel: '', returnToStart: false, workStart: '08:00', workEnd: '17:00', visitMinutes: 60,
};
const BREAK_MINUTES = 30;

/** The country office a day can start from: only Uganda's has its place recorded. */
export function office(): { label: string; point: LatLng } | null {
  return home().code === 'UG' ? { label: 'Edify Uganda Office (Kampala)', point: { lat: 0.3136, lng: 32.5811 } } : null;
}

/** The settings a day opens with: a saved route's own, or the usual ones. */
export function settingsOf(day: SmartDay): DaySettings {
  const plan = day.reopened ? day.saved_plan : null;
  if (!plan) return USUAL_DAY;
  const at = office()?.point;
  const isOffice = Boolean(plan.start && at && at.lat === plan.start.lat && at.lng === plan.start.lng);
  return {
    mode: day.result.mode === 'as_given' ? USUAL_DAY.mode : day.result.mode,
    transport: plan.transport_mode === 'TWO_WHEELER' ? 'TWO_WHEELER' : 'DRIVE',
    start: !plan.start ? 'first_school' : isOffice ? 'office' : 'saved',
    startPoint: plan.start ?? null,
    startLabel: plan.start ? plan.start_label || 'Saved starting point' : '',
    returnToStart: Boolean(plan.start && plan.end),
    workStart: plan.settings?.work_start || USUAL_DAY.workStart,
    workEnd: plan.settings?.work_end || USUAL_DAY.workEnd,
    visitMinutes: plan.settings?.visit_minutes || USUAL_DAY.visitMinutes,
  };
}

const minutesOf = (time: string) => Number(time.slice(0, 2)) * 60 + Number(time.slice(3, 5));

/** Why the day cannot be planned with these hours, or '' (routeplan's checkDay). */
export function dayProblem({ workStart, workEnd }: Pick<DaySettings, 'workStart' | 'workEnd'>): string {
  return minutesOf(workEnd) < minutesOf(workStart) + 60 ? 'The work end must be at least an hour after the work start.' : '';
}

/** The half hours of a working day, with a saved time that is not one of them. */
export function timeChoices(now: string): { value: string; label: string }[] {
  const times = new Set([now]);
  for (let at = 5 * 60; at <= 22 * 60; at += 30) times.add(`${String(Math.floor(at / 60)).padStart(2, '0')}:${String(at % 60).padStart(2, '0')}`);
  return [...times].sort().map((value) => ({ value, label: value }));
}

/** The visit lengths a route is planned with, 15 minutes to 4 hours. */
export function visitChoices(now: number): { value: string; label: string }[] {
  const lengths = new Set([now, 15, 30, 45, 60, 75, 90, 105, 120, 150, 180, 210, 240]);
  return [...lengths].sort((a, b) => a - b).map((n) => ({ value: String(n), label: `${n} minutes` }));
}

/** Why a school is left out when the person took it off themselves. */
export const LEFT_BY_CHOICE = 'left_out';
/** A school left out for these has no place to go to until its location is fixed. */
const NO_PLACE = new Set(['missing_gps', 'invalid_gps']);

export const hasPlace = (school: Pick<LeftOutSchool, 'reason_code'>) => !NO_PLACE.has(school.reason_code);

/** The schools a new route is worked out over: all of the day's, but those the person took off. */
export function schoolsToRoute(result: Pick<SmartResult, 'stops' | 'excluded'>): string[] {
  return [...result.stops.map((s) => s.school_id), ...result.excluded.filter((e) => e.reason_code !== LEFT_BY_CHOICE).map((e) => e.school_id)];
}

/** The schools in the order on screen, for a change of that order alone. */
export function schoolsAsOrdered(result: Pick<SmartResult, 'stops' | 'excluded'>, order: readonly string[]): string[] {
  return [...order, ...result.excluded.filter((e) => !hasPlace(e)).map((e) => e.school_id)];
}

/** The order with one school moved a place up or down. */
export function moved(order: readonly string[], id: string, by: -1 | 1): string[] {
  const next = [...order];
  const at = next.indexOf(id);
  const to = at + by;
  if (at < 0 || to < 0 || to >= next.length) return next;
  [next[at], next[to]] = [next[to]!, next[at]!];
  return next;
}

/** The schools to route once My Plan's changes are taken in. */
export function withPlanChanges(ids: readonly string[], check: PlanCheck): string[] {
  const gone = new Set(check.gone_school_ids ?? []);
  return [...new Set([...ids.filter((id) => !gone.has(id)), ...(check.added_school_ids ?? [])])];
}

const startOf = (settings: DaySettings) => (settings.start === 'first_school' ? { start: null, start_label: '' } : { start: settings.startPoint, start_label: settings.startLabel });
const endOf = (settings: DaySettings) =>
  settings.returnToStart && settings.start !== 'first_school' ? { end: settings.startPoint, end_label: settings.startLabel } : { end: null, end_label: '' };

/** The request that works a route out; the schools it goes without stay listed. */
export function optimizeRequest(date: string, settings: DaySettings, ids: readonly string[], locked: ReadonlySet<string>, result: SmartResult | null, change: { mode?: RouteMode; takenOff?: string; gone?: readonly string[]; keepOrder?: boolean } = {}) {
  const onRoute = new Set([...ids, ...(change.gone ?? [])]);
  const removed = (result?.stops ?? []).filter((s) => s.school_id === change.takenOff && s.planned_activity_id).map((s) => ({ school_id: s.school_id, reason_code: LEFT_BY_CHOICE }));
  return {
    date,
    mode: change.mode ?? settings.mode,
    transport_mode: settings.transport,
    work_start: settings.workStart,
    work_end: settings.workEnd,
    visit_minutes: settings.visitMinutes,
    break_minutes: BREAK_MINUTES,
    ...startOf(settings),
    ...endOf(settings),
    school_ids: [...ids],
    locked_school_ids: [...locked],
    left_out: [...(result?.excluded ?? []).map((e) => ({ school_id: e.school_id, reason_code: e.reason_code })), ...removed].filter((x) => !onRoute.has(x.school_id)),
    keep_order: change.keepOrder ?? false,
  };
}

/** The request that keeps the route on screen for the day. */
export function saveRequest(date: string, settings: DaySettings, locked: ReadonlySet<string>, result: SmartResult, plannedIds: readonly string[]) {
  const onRoute = new Set(result.stops.map((s) => s.school_id));
  const why = new Map(result.excluded.map((e) => [e.school_id, e.reason_code]));
  return {
    date,
    optimization_mode: result.mode,
    transport_mode: settings.transport,
    ...startOf(settings),
    ...endOf(settings),
    estimated_meters: result.totals.road_meters,
    estimated_seconds: result.totals.road_seconds,
    visit_minutes: result.totals.visit_minutes,
    field_minutes: result.totals.field_minutes,
    input_hash: result.input_hash,
    alternatives_count: result.alternatives.length,
    stops: result.stops,
    work_start: settings.workStart,
    work_end: settings.workEnd,
    visit_length_minutes: settings.visitMinutes,
    locked_school_ids: [...locked],
    left_out: [...new Set([...plannedIds, ...why.keys()])].filter((id) => !onRoute.has(id)).map((id) => ({ school_id: id, reason_code: why.get(id) ?? LEFT_BY_CHOICE })),
  };
}

/** The route as the screens and the map draw it. */
export function itineraryOf(result: SmartResult): Itinerary {
  const { totals } = result;
  return create(ItinerarySchema, {
    mode: result.mode,
    startLabel: result.start_label ?? '',
    ...(result.start ? { start: { lat: result.start.lat, lng: result.start.lng } } : {}),
    stops: result.stops.map((s, i) => ({
      order: s.order,
      kind: s.kind,
      arrival: s.arrival,
      departure: s.departure,
      visitMinutes: s.visit_minutes,
      locked: s.locked,
      conflict: s.conflict ?? '',
      school: {
        schoolId: s.school_id,
        code: s.school_code,
        name: s.school_name,
        district: s.district,
        cluster: s.cluster,
        category: s.category,
        status: s.status,
        activityId: s.planned_activity_id ?? '',
        locationStatus: s.location_status,
        locationVersion: s.location_version,
        canOpenProfile: true,
        ...(s.point ? { point: { lat: s.point.lat, lng: s.point.lng } } : {}),
        ...(s.entrance ? { entrance: { lat: s.entrance.lat, lng: s.entrance.lng } } : {}),
      },
      leg: {
        fromLabel: s.from_label,
        toSchoolId: s.school_id,
        roadAvailable: s.road_available,
        roadMeters: BigInt(Math.round(s.road_meters)),
        roadSeconds: BigInt(Math.round(s.road_seconds)),
        straightLineMeters: BigInt(Math.round(s.straight_line_meters)),
        roadStatus: s.road_status ?? '',
        // The whole road line rides on the first leg, where the map reads it.
        path: i === 0 && result.path_is_road ? result.path.map((p) => ({ lat: p.lat, lng: p.lng })) : [],
      },
    })),
    totals: {
      roadComplete: totals.road_complete,
      roadMeters: BigInt(Math.round(totals.road_meters)),
      roadSeconds: BigInt(Math.round(totals.road_seconds)),
      straightLineMeters: BigInt(Math.round(totals.straight_line_meters)),
      visitMinutes: totals.visit_minutes,
      fieldMinutes: totals.field_minutes,
      selected: result.stops.length,
      feasible: result.stops.filter((s) => !s.conflict).length,
    },
    conflicts: [...result.stops.filter((s) => s.conflict).map((s) => `${s.school_name}: ${s.conflict}`), ...(result.return_conflict ? [result.return_conflict] : [])],
    explanation: result.recommendation_note,
    unplaced: result.excluded
      .filter((e) => !hasPlace(e))
      .map((e) => create(SchoolPinSchema, { schoolId: e.school_id, code: e.school_code, name: e.school_name, district: e.district, activityId: e.planned_activity_id ?? '', locationStatus: e.location_status })),
  });
}

/** What directions cover: on a running day only the schools still ahead, from the last one reached. */
export function directionsOver(
  stops: readonly Pick<SmartStop, 'school_id' | 'school_name' | 'status' | 'point' | 'entrance'>[],
  checkIns: readonly { schoolId: string; arrivedAt: string }[],
  running: boolean,
): { ids: string[]; from: { point: LatLng; label: string } | null } {
  if (!running) return { ids: stops.map((s) => s.school_id), from: null };
  const reached = new Map(checkIns.filter((c) => c.arrivedAt).map((c) => [c.schoolId, Date.parse(c.arrivedAt)]));
  const last = stops.filter((s) => reached.has(s.school_id)).sort((a, b) => reached.get(b.school_id)! - reached.get(a.school_id)!)[0];
  const point = last?.entrance ?? last?.point;
  return {
    ids: stops.filter((s) => !reached.has(s.school_id) && s.status !== 'completed').map((s) => s.school_id),
    from: last && point ? { point, label: last.school_name } : null,
  };
}

export const ROAD_PROBLEMS: readonly { value: string; label: string }[] = [
  { value: 'road_closed', label: 'Road closed' },
  { value: 'road_flooded', label: 'Road flooded' },
  { value: 'bridge_damaged', label: 'Bridge damaged' },
  { value: 'under_construction', label: 'Under construction' },
  { value: 'poor_condition', label: 'Poor road condition' },
  { value: 'severe_congestion', label: 'Severe congestion' },
  { value: 'road_reopened', label: 'Road reopened' },
];

export const ROAD_IMPACTS: readonly { value: string; label: string }[] = [
  { value: 'impassable', label: 'Impassable' },
  { value: 'delay', label: 'Major delay' },
  { value: 'advisory', label: 'Advisory' },
];

/** The travel impact a kind of road report starts on; the person can change it. */
export function usualImpact(category: string): string {
  if (category === 'road_closed' || category === 'road_flooded' || category === 'bridge_damaged') return 'impassable';
  return category === 'road_reopened' ? 'advisory' : 'delay';
}
