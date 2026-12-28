/**
 * The Smart Route Planner in the app (owner design, 2026-11-14): the
 * planner (map, recommended route, Optimise Route) and the Route Details
 * (itinerary, nearby schools, directions, the field day). Re-ordering and
 * optimising change this route only; Add to Plan opens the existing Schedule
 * visit drawer, which is the only way a school joins the official plan.
 * Save Plan keeps the order for the day on the server (it opens on it on any
 * device); Start Field Day records the start, each stop's arrival and
 * departure, and the end (2026-11-16). Neither completes a visit.
 */
import { useCallback, useEffect, useMemo, useState } from 'react';
import { ActivityIndicator, StyleSheet, Text, View } from 'react-native';

import { ApiError } from '../../api/connect';
import { useSession } from '../../auth/SessionContext';
import { RoutePlannerService } from '../../gen/edify/routes/v1/routes_pb';
import type { GetFieldDayResponse, Itinerary, SavedFieldDay } from '../../gen/edify/routes/v1/routes_pb';
import { fonts, spacing, useTheme } from '../../theme';
import { PlanningDrawer } from '../../ui/planning/PlanningDrawer';
import { InAppNavigationModal } from './InAppNavigationModal';
import type { InAppNavigationModalProps } from './InAppNavigationModal';
import { locate, messageOf } from './LocationReportParts';
import { RoadReportsSheet } from './RoadReportsSheet';
import { PIN_TONES, ROUTE_DETAILS_URL, ROUTE_URL, dateOf, dayClock, fieldDayState, legText, nearOf, routeUrl, shortName } from './routeData';
import type { MapScene } from './routeMapHtml';
import { SMART_ROUTE, USUAL_DAY, dayProblem, directionsOver, itineraryOf, moved, optimizeRequest, saveRequest, schoolsAsOrdered, schoolsToRoute, settingsOf, withPlanChanges } from './smartRoute';
import type { DaySettings, PlanCheck, RoadReport, RouteMode, SmartDay, SmartResult } from './smartRoute';
import { RouteDetailsScreen, RoutePlannerScreen } from './RouteScreens';

export interface RouteFlowProps {
  readonly url: string;
  readonly onOpen: (url: string, label: string) => void;
  readonly onOpenSchool: (schoolId: string) => void;
}

function today(): string {
  const now = new Date();
  const local = new Date(now.getTime() - now.getTimezoneOffset() * 60_000);
  return local.toISOString().slice(0, 10);
}

/** The map's pins for an itinerary, as the mobile design draws them. */
export function sceneOf(itinerary: Itinerary | undefined): MapScene {
  const stops = itinerary?.stops ?? [];
  const pins = stops
    .filter((s) => s.school?.point)
    .map((s) => {
      const tone = s.school?.status === 'completed' ? PIN_TONES.completed : s.kind === 'recommended' ? PIN_TONES.suggested : PIN_TONES.planned;
      const leg = legText(s.leg);
      return {
        id: s.school!.schoolId,
        order: String(s.order),
        name: shortName(s.school!.name),
        detail: leg ? `(${leg.replace(' (straight line)', ', straight line')})` : '',
        lat: s.school!.point!.lat,
        lng: s.school!.point!.lng,
        tone,
      };
    });
  const path = (stops[0]?.leg?.path ?? []).map((p) => [p.lng, p.lat] as [number, number]);
  // A legend only explains pins that are there.
  const legend: MapScene['legend'] = pins.length ? [{ label: 'Planned School', tone: PIN_TONES.planned }] : [];
  if (stops.some((s) => s.kind === 'recommended')) legend.push({ label: 'Recommended', tone: PIN_TONES.suggested });
  if (stops.some((s) => s.school?.status === 'completed')) legend.push({ label: 'Completed', tone: PIN_TONES.completed });
  return { pins, path, legend };
}

/** The map around one school: it (plain blue) and its eligible neighbours (lighter blue). */
export function nearScene(day: GetFieldDayResponse): MapScene {
  const pins: MapScene['pins'] = [];
  const focus = day.focus;
  if (focus?.point) pins.push({ id: focus.schoolId, order: '', name: shortName(focus.name), detail: '', lat: focus.point.lat, lng: focus.point.lng, tone: PIN_TONES.completed });
  for (const s of day.suggestions) {
    const p = s.school?.point;
    if (!s.school || !p) continue;
    pins.push({ id: s.school.schoolId, order: '', name: shortName(s.school.name), detail: `(${(Number(s.addedMeters) / 1000).toFixed(1)} km away)`, lat: p.lat, lng: p.lng, tone: PIN_TONES.nearby });
  }
  const legend: MapScene['legend'] = pins.length ? [{ label: 'This school', tone: PIN_TONES.completed }, { label: 'Nearby eligible', tone: PIN_TONES.nearby }] : [];
  return { pins, path: [], legend, join: false, primaryId: focus?.schoolId };
}

export function RouteFlow({ url, onOpen, onOpenSchool }: RouteFlowProps) {
  const { api } = useSession();
  const { colors } = useTheme();
  const [date, setDateState] = useState(() => dateOf(url) || today());
  // Find Nearby Schools: the school the planner is around.
  const near = nearOf(url);
  // The day rides in the route's URL, so coming back from a school keeps it.
  const setDate = (next: string) => {
    setDateState(next);
    onOpen(routeUrl(url.startsWith(ROUTE_DETAILS_URL) ? ROUTE_DETAILS_URL : ROUTE_URL, next, near), 'Smart Route Planner');
  };
  const [district, setDistrict] = useState('');
  const [day, setDay] = useState<GetFieldDayResponse | null>(null);
  // The route on screen, the settings it is worked out with, and the last answer that failed.
  const [result, setResult] = useState<SmartResult | null>(null);
  const [settings, setSettings] = useState<DaySettings>(USUAL_DAY);
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);
  const [locked, setLocked] = useState<ReadonlySet<string>>(new Set());
  const [scheduling, setScheduling] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [saved, setSaved] = useState<SavedFieldDay | undefined>(undefined);
  const [check, setCheck] = useState<PlanCheck | null>(null);
  const [roads, setRoads] = useState<{ reports: RoadReport[]; mayReview: boolean }>({ reports: [], mayReview: false });
  const [isRoadsOpen, setIsRoadsOpen] = useState(false);
  const [way, setWay] = useState<Pick<InAppNavigationModalProps, 'stops' | 'from'> | null>(null);
  const isDetails = url.startsWith(ROUTE_DETAILS_URL);
  const dated = (base: string) => routeUrl(base, date, near);

  const askDay = useCallback(
    () => api.call(RoutePlannerService.method.getFieldDay, { date, districtId: district, clusterId: '', nearSchoolId: near }),
    [api, date, district, near],
  );

  // Whether My Plan has changed since the route was saved. Nothing depends on the answer, so a failure says nothing.
  const checkPlan = useCallback(
    () => api.json<PlanCheck>(`${SMART_ROUTE}/validate`, { date }).then(setCheck, () => setCheck(null)),
    [api, date],
  );

  const load = useCallback(async () => {
    setError('');
    try {
      const [answer, smart] = await Promise.all([askDay(), api.json<SmartDay>(`${SMART_ROUTE}/day?date=${encodeURIComponent(date)}`)]);
      setDay(answer);
      setSaved(answer.saved);
      setNotice(answer.provider?.message ?? '');
      setResult(smart.result);
      setSettings(settingsOf(smart));
      setLocked(new Set(smart.reopened ? (smart.saved_plan?.settings?.locked_school_ids ?? []) : []));
      setRoads({ reports: smart.road_conditions ?? [], mayReview: smart.may_review_roads });
      void checkPlan();
    } catch (cause) {
      setError(cause instanceof ApiError ? cause.message : 'The route could not be loaded. Please try again.');
    }
  }, [api, askDay, checkPlan, date]);

  useEffect(() => {
    void load();
  }, [load]);

  const itinerary = useMemo(() => (result ? itineraryOf(result) : undefined), [result]);
  const order = (result?.stops ?? []).map((s) => s.school_id);

  // Work the route out: over these schools, with the settings on screen.
  const plan = async (ids: readonly string[], change: { mode?: RouteMode; takenOff?: string; gone?: readonly string[]; keepOrder?: boolean; locks?: ReadonlySet<string> } = {}, said = '') => {
    const problem = dayProblem(settings);
    if (ids.length === 0 || problem) {
      setNotice(problem);
      return false;
    }
    setIsBusy(true);
    try {
      const answer = await api.json<{ result: SmartResult }>(`${SMART_ROUTE}/optimize`, optimizeRequest(date, settings, ids, change.locks ?? locked, result, change));
      setResult(answer.result);
      setNotice(said || (answer.result.path_is_road ? '' : (answer.result.warnings[0] ?? '')));
      return true;
    } catch (cause) {
      setNotice(messageOf(cause, 'The route could not be worked out.'));
      return false;
    } finally {
      setIsBusy(false);
    }
  };

  const fieldDay = fieldDayState(saved, date, today());
  const isFieldDay = fieldDay.running;

  const optimise = () => {
    if (!result) return;
    if (!isFieldDay) {
      void plan(schoolsToRoute(result));
      return;
    }
    // On a running day the schools already reached stay where they are, first; only the rest are re-ordered.
    const ahead = new Set(directionsOver(result.stops, saved?.stops ?? [], true).ids);
    const done = order.filter((id) => !ahead.has(id));
    void plan([...done, ...order.filter((id) => ahead.has(id))], { locks: new Set([...done, ...locked]) });
  };

  // Keep the route on screen for the day, with all it was worked out with.
  const keepRoute = (route: SmartResult) => api.json(`${SMART_ROUTE}/save`, saveRequest(date, settings, locked, route, (day?.planned ?? []).map((p) => p.schoolId)));

  // Save Plan: the order on screen, kept on the server for this day.
  const save = async () => {
    if (!result?.stops.length) return;
    setIsBusy(true);
    try {
      await keepRoute(result);
      const answer = await api.call(RoutePlannerService.method.saveFieldDay, { date, schoolIds: order });
      setSaved(answer.saved);
      setNotice(`Plan saved at ${dayClock(answer.saved?.savedAt ?? '')}. It opens in this order on any device.`);
      void checkPlan();
    } catch (cause) {
      setNotice(cause instanceof ApiError ? cause.message : 'The plan could not be saved. Please try again.');
    } finally {
      setIsBusy(false);
    }
  };

  // Start Field Day, a stop's arrival or departure, and the day's end.
  const record = async (event: 'start' | 'arrive' | 'leave' | 'end', schoolId = '') => {
    setIsBusy(true);
    try {
      // The day starts on the route on screen, so that is the route it reopens with.
      if (event === 'start' && result) await keepRoute(result);
      const answer = await api.call(RoutePlannerService.method.recordFieldDay, { date, event, schoolId, schoolIds: event === 'start' ? order : [] });
      setSaved(answer.saved);
      if (event === 'start' || event === 'end') await load();
      setNotice(event === 'start' ? 'Field day started. Mark each school as you arrive and leave.' : event === 'end' ? 'Field day ended.' : '');
    } catch (cause) {
      setNotice(cause instanceof ApiError ? cause.message : 'The field day could not be saved. Please try again.');
    } finally {
      setIsBusy(false);
    }
  };

  // A visit was added to the plan: when it is on this day, it joins the route as it stands.
  const takeNewVisits = async (message: string) => {
    try {
      const answer = await askDay();
      setDay(answer);
      const known = new Set([...order, ...(result?.excluded ?? []).map((e) => e.school_id)]);
      const added = answer.planned.map((p) => p.schoolId).filter((id) => !known.has(id));
      if (result && added.length > 0) await plan([...schoolsToRoute(result), ...added], {}, message);
      else setNotice(message);
    } catch {
      setNotice(message);
    }
  };

  // The saved route follows My Plan again; it stays as it was saved until it is saved once more.
  const takePlanChanges = async () => {
    if (!result || !check) return;
    const done = await plan(withPlanChanges(schoolsToRoute(result), check), { gone: check.gone_school_ids ?? [] }, 'The route now follows My Plan. Press Save Plan to keep it.');
    if (done) setCheck(null);
  };

  // The phone's place becomes the start only once it is known.
  const startHere = async () => {
    setNotice('Finding your location…');
    try {
      const { lat, lng } = await locate();
      setSettings((now) => ({ ...now, start: 'gps', startPoint: { lat, lng }, startLabel: 'Current GPS Location' }));
      setNotice('The route will start where you are now. Press Optimise Route to work it out.');
    } catch {
      setNotice('Your location could not be read, so the start has not changed. Allow location access and choose it again.');
    }
  };

  const directions = () => {
    const { ids, from } = directionsOver(result?.stops ?? [], saved?.stops ?? [], isFieldDay);
    if (ids.length === 0) {
      setNotice('Every school on this route has been reached.');
      return;
    }
    const stops = ids.map((id) => result!.stops.find((s) => s.school_id === id)!).map((s) => ({ id: s.school_id, name: s.school_name, point: s.point }));
    const start = settings.start !== 'first_school' && settings.startPoint ? { point: settings.startPoint, label: settings.startLabel } : null;
    setWay({ stops, from: from ?? start });
  };

  const scene = useMemo(() => (day?.focus ? nearScene(day) : sceneOf(itinerary)), [day, itinerary]);
  const areaLabel = district ? (day?.districts.find((d) => d.value === district)?.label ?? '') : day?.areaLabel ?? '';

  if (error) {
    return (
      <View style={styles.centered}>
        <Text style={[styles.message, { color: colors.text }]}>{error}</Text>
      </View>
    );
  }
  if (!day) {
    return (
      <View style={styles.centered}>
        <ActivityIndicator color={colors.primary} />
      </View>
    );
  }

  const common = {
    day,
    itinerary,
    result,
    scene,
    date,
    areaLabel,
    notice,
    isBusy,
    onSelectSchool: onOpenSchool,
    roadReportCount: roads.reports.length,
    onRoads: () => setIsRoadsOpen(true),
  };
  return (
    <View style={styles.flex}>
      {isDetails ? (
        <RouteDetailsScreen
          {...common}
          locked={locked}
          fieldDay={fieldDay}
          saved={saved}
          onSave={() => void save()}
          onRecord={(event, schoolId) => void record(event, schoolId)}
          onBack={() => onOpen(dated('route:planner'), 'Smart Route Planner')}
          onToggleLock={(id) => {
            const next = new Set(locked);
            if (next.has(id)) next.delete(id);
            else next.add(id);
            setLocked(next);
          }}
          settings={settings}
          onSettings={setSettings}
          onStartHere={() => void startHere()}
          onRecalculate={optimise}
          onKeepOrder={() => result && void plan(schoolsAsOrdered(result, order), { mode: 'as_given' })}
          onMove={(id, by) => result && void plan(schoolsAsOrdered(result, moved(order, id, by)), { mode: 'as_given' })}
          onRemove={(id) => result && void plan(schoolsToRoute(result).filter((other) => other !== id), { takenOff: id })}
          onAddToRoute={(id) => result && void plan([...new Set([...schoolsToRoute(result), id])])}
          planChanges={check?.plan_changes ?? []}
          onTakePlanChanges={() => void takePlanChanges()}
          onAddToPlan={(id) => setScheduling(id)}
          onDirections={directions}
          onRefresh={() => void load()}
        />
      ) : (
        <RoutePlannerScreen
          {...common}
          district={district}
          onDate={setDate}
          onDistrict={setDistrict}
          onOptimise={optimise}
          onOpenDetails={() => onOpen(dated(ROUTE_DETAILS_URL), 'Route Details')}
          onClearNear={() => onOpen(routeUrl(ROUTE_URL, date, ''), 'Smart Route Planner')}
          onAddToPlan={(id) => setScheduling(id)}
        />
      )}
      {scheduling ? (
        <PlanningDrawer
          schoolId={scheduling}
          kind="schedule"
          onClose={() => setScheduling(null)}
          onSaved={(message) => {
            setScheduling(null);
            void takeNewVisits(message);
          }}
          onOpenWeb={() => setScheduling(null)}
        />
      ) : null}
      {way ? <InAppNavigationModal {...way} date={date} settings={settings} isToday={date === today()} isRunning={isFieldDay} onClose={() => setWay(null)} /> : null}
      {isRoadsOpen ? (
        <RoadReportsSheet
          reports={roads.reports}
          mayReview={roads.mayReview}
          stops={result?.stops ?? []}
          onClose={() => setIsRoadsOpen(false)}
          onChanged={(reports, said) => {
            setRoads((now) => ({ ...now, reports }));
            // The same route, judged again with the roads as they are now reported.
            if (result?.stops.length) void plan(order, { mode: result.mode, keepOrder: true }, said);
            else setNotice(said);
          }}
        />
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  flex: { flex: 1 },
  centered: { flex: 1, alignItems: 'center', justifyContent: 'center', padding: spacing.xl },
  message: { fontFamily: fonts.medium, fontSize: 15, textAlign: 'center' },
});
