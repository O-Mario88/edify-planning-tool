/**
 * The two Smart Route Planner screens as the owner's mobile design draws
 * them: the planner (map first, the recommended route card, the four
 * figures, Optimise Route) and Route Details (itinerary, map, options, the
 * schools near the route, Get Directions and Start Field Day).
 */
import { useState } from 'react';
import { Pressable, ScrollView, StyleSheet, Text, View } from 'react-native';
import {
  ArrowLeft,
  Car,
  CheckCircle2,
  ChevronRight,
  Clock,
  List,
  TriangleAlert,
  Map as MapIcon,
  MapPin,
  Navigation,
  Play,
  Save,
  School,
  SlidersHorizontal,
  Sparkles,
  Star,
  Target,
  CalendarDays,
  ArrowDownUp,
} from 'lucide-react-native';

import type { GetFieldDayResponse, Itinerary, ItineraryStop, SavedFieldDay, StopCheckIn, Suggestion } from '../../gen/edify/routes/v1/routes_pb';
import { fonts, radius, spacing, useTheme } from '../../theme';
import { DateField } from '../../ui/DateField';
import { Select } from '../../ui/Select';
import { PIN_TONES, dayClock, hrMin, km, legFigures, legText, totalFigures } from './routeData';
import type { FieldDayState } from './routeData';
import type { MapScene } from './routeMapHtml';
import { RouteMapView } from './RouteMapView';
import { DaySettingsForm, OrderList } from './RouteOptions';
import { LEFT_BY_CHOICE, dayProblem, hasPlace } from './smartRoute';
import type { DaySettings, SmartResult } from './smartRoute';

interface Common {
  readonly day: GetFieldDayResponse;
  readonly itinerary: Itinerary | undefined;
  readonly result: SmartResult | null;
  readonly scene: MapScene;
  readonly date: string;
  readonly areaLabel: string;
  readonly notice: string;
  readonly isBusy: boolean;
  readonly onSelectSchool: (schoolId: string) => void;
}

const longDate = (iso: string) =>
  new Date(`${iso}T12:00:00`).toLocaleDateString('en-GB', { weekday: 'short', day: '2-digit', month: 'short', year: 'numeric' }).replace(',', ',');

function Figure({ icon, value, label, tint }: { icon: React.ReactNode; value: string; label: string; tint?: string }) {
  const { colors } = useTheme();
  return (
    <View style={styles.figure} accessible accessibilityLabel={`${value} ${label}`}>
      <View style={{ height: 26, justifyContent: 'center' }}>{icon}</View>
      <Text style={[styles.figureValue, { color: tint ?? colors.text }]} numberOfLines={1} adjustsFontSizeToFit minimumFontScale={0.7}>
        {value}
      </Text>
      <Text style={[styles.figureLabel, { color: colors.textMuted }]} numberOfLines={1} adjustsFontSizeToFit minimumFontScale={0.75}>
        {label}
      </Text>
    </View>
  );
}

function Segment<T extends string>({ value, options, onChange }: { value: T; options: readonly { key: T; label: string; icon: React.ReactNode }[]; onChange: (v: T) => void }) {
  const { colors } = useTheme();
  return (
    <View style={[styles.segment, { backgroundColor: colors.surface, borderColor: colors.border }]} accessibilityRole="tablist">
      {options.map((o) => {
        const active = o.key === value;
        return (
          <Pressable
            key={o.key}
            onPress={() => onChange(o.key)}
            accessibilityRole="tab"
            accessibilityState={{ selected: active }}
            style={[styles.segmentItem, active && { backgroundColor: colors.primary }]}
          >
            {o.icon}
            <Text style={[styles.segmentText, { color: active ? '#fff' : colors.text }]}>{o.label}</Text>
          </Pressable>
        );
      })}
    </View>
  );
}

function Notice({ text }: { text: string }) {
  const { colors } = useTheme();
  if (!text) return null;
  return <Text style={[styles.notice, { color: colors.text, backgroundColor: colors.surface, borderColor: colors.border }]}>{text}</Text>;
}

function StopList({ stops, onSelect }: { stops: readonly ItineraryStop[]; onSelect: (id: string) => void }) {
  const { colors } = useTheme();
  return (
    <View>
      {stops.map((s) => (
        <Pressable key={s.school?.schoolId} onPress={() => s.school && onSelect(s.school.schoolId)} style={[styles.listRow, { borderColor: colors.border }]}>
          <View style={[styles.dot, { backgroundColor: s.kind === 'recommended' ? PIN_TONES.suggested : PIN_TONES.planned }]}>
            <Text style={styles.dotText}>{s.order}</Text>
          </View>
          <View style={styles.flex}>
            <Text style={[styles.rowTitle, { color: colors.text }]}>{s.school?.name}</Text>
            <Text style={[styles.rowSub, { color: colors.textMuted }]}>
              Arrive {s.arrival} · {legFigures(s.leg) ? legText(s.leg) : 'First stop'}
            </Text>
          </View>
        </Pressable>
      ))}
    </View>
  );
}

export function RoutePlannerScreen({
  day,
  itinerary,
  result,
  scene,
  date,
  district,
  notice,
  isBusy,
  onDate,
  onDistrict,
  onOptimise,
  onOpenDetails,
  onSelectSchool,
  onClearNear,
  onAddToPlan,
  roadReportCount,
  onRoads,
}: Common & {
  readonly district: string;
  readonly onDate: (v: string) => void;
  readonly onDistrict: (v: string) => void;
  readonly onOptimise: () => void;
  readonly onOpenDetails: () => void;
  readonly onClearNear: () => void;
  readonly onAddToPlan: (schoolId: string) => void;
  readonly roadReportCount: number;
  readonly onRoads: () => void;
}) {
  const { colors } = useTheme();
  const [view, setView] = useState<'map' | 'list'>('map');
  const total = totalFigures(itinerary?.totals);
  const stops = itinerary?.stops ?? [];
  return (
    <ScrollView contentContainerStyle={styles.page} style={{ backgroundColor: colors.bg }}>
      <View style={styles.titleRow}>
        <MapPin size={34} color={colors.primary} fill={colors.primary} stroke="#ffffff" strokeWidth={1.5} />
        <View style={styles.flex}>
          <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
            Smart Route Planner
          </Text>
          <Text style={[styles.subtitle, { color: colors.textMuted }]}>Plan, optimise and navigate your school visits</Text>
        </View>
      </View>
      <View style={styles.pickers}>
        <View style={styles.flex}>
          <DateField label="Field day" value={date} onChange={(v) => v && onDate(v)} />
        </View>
        <View style={styles.flex}>
          <Select
            label="District"
            value={district}
            placeholder="All districts"
            hasEmptyChoice
            choices={day.districts.map((d) => ({ value: d.value, label: `${d.label} District` }))}
            onChange={onDistrict}
            variant="filter"
          />
        </View>
      </View>
      <Segment
        value={view}
        onChange={setView}
        options={[
          { key: 'map', label: 'Map View', icon: <MapIcon size={20} color={view === 'map' ? '#fff' : colors.text} /> },
          { key: 'list', label: 'List View', icon: <List size={20} color={view === 'list' ? '#fff' : colors.text} /> },
        ]}
      />
      {day.focus ? (
        <View style={styles.nearBanner} accessibilityRole="summary">
          <Text style={styles.nearTitle}>
            Schools near {day.focus.name} (ID {day.focus.code})
          </Text>
          <Text style={styles.nearText}>
            {day.focus.point
              ? 'The eligible schools around it, nearest first, on the map and below.'
              : 'This school has no usable location, so nearby schools cannot be found. It still appears in every list and plan.'}
          </Text>
          <Pressable onPress={onClearNear} style={[styles.nearButton, { borderColor: colors.primary }]} accessibilityRole="button">
            <Text style={[styles.outlineText, { color: colors.primary }]}>Show my day</Text>
          </Pressable>
        </View>
      ) : null}
      <Notice text={notice} />
      {view === 'map' ? (
        <View style={[styles.mapCard, { borderColor: colors.border }]}>
          <RouteMapView scene={scene} onSelect={onSelectSchool} otherwise="Your route is in List View." />
          {stops.length && !day.focus ? (
            <Pressable onPress={onOpenDetails} style={styles.routeCard} accessibilityRole="button" accessibilityLabel="Open the day's route">
              <CheckCircle2 size={26} color="#ffffff" fill={colors.primary} />
              <View>
                <Text style={[styles.routeCardTitle, { color: colors.primary }]}>{result?.is_recommended ? 'Recommended Route' : 'Your Route'}</Text>
                <Text style={styles.routeCardSub}>
                  {km(total.meters)}
                  {total.road ? ` • ${hrMin(total.seconds)}` : ''}
                </Text>
              </View>
              <ChevronRight size={20} color="#0f172a" />
            </Pressable>
          ) : null}
        </View>
      ) : (
        <View style={[styles.card, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          {stops.length ? <StopList stops={stops} onSelect={onSelectSchool} /> : <Text style={[styles.rowSub, { color: colors.textMuted }]}>No school visits are planned on {longDate(date)}.</Text>}
        </View>
      )}
      {day.focus?.point ? (
        <View style={[styles.card, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          <View style={styles.inline}>
            <Star size={22} color="#0284c7" fill="#0284c7" />
            <Text style={[styles.sectionTitle, styles.inlineText, { color: colors.text }]}>Schools Near {day.focus.name}</Text>
          </View>
          {day.suggestions.length === 0 ? <Text style={[styles.rowSub, { color: colors.textMuted }]}>No eligible schools near this school.</Text> : null}
          {day.suggestions.map((sg) => (
            <SuggestionRow
              key={sg.school?.schoolId}
              s={sg}
              isAround
              onAdd={() => sg.school && onAddToPlan(sg.school.schoolId)}
              onSelect={() => sg.school && onSelectSchool(sg.school.schoolId)}
            />
          ))}
        </View>
      ) : null}
      <View style={[styles.figures, { backgroundColor: colors.surface, borderColor: colors.border }]}>
        <Figure icon={<Car size={26} color={colors.text} />} value={km(total.meters)} label="Distance" />
        <Figure icon={<Clock size={24} color={colors.text} />} value={total.road ? hrMin(total.seconds) : '—'} label="Travel Time" />
        <Figure icon={<School size={24} color={colors.text} />} value={String(itinerary?.totals?.selected ?? 0)} label="Schools" />
        <Figure icon={<Star size={24} color="#f59e0b" fill="#f59e0b" />} value={String(day.suggestions.length)} label="Recommended" />
      </View>
      {!total.road && stops.length > 1 ? (
        <Text style={[styles.measure, { color: colors.textMuted }]}>Straight-line distances: road distances are unavailable just now.</Text>
      ) : null}
      <Pressable
        onPress={onOptimise}
        disabled={isBusy || stops.length === 0}
        style={[styles.primary, { backgroundColor: colors.primary, opacity: isBusy || stops.length === 0 ? 0.6 : 1 }]}
        accessibilityRole="button"
      >
        <Sparkles size={22} color="#fff" />
        <Text style={styles.primaryText}>{isBusy ? 'Working…' : 'Optimise Route'}</Text>
      </Pressable>
      <Pressable onPress={onRoads} style={styles.outlineWide} accessibilityRole="button">
        <TriangleAlert size={20} color="#0f172a" />
        <Text style={[styles.outlineText, { color: colors.primary }]}>Road Reports ({roadReportCount})</Text>
      </Pressable>
    </ScrollView>
  );
}

function SuggestionRow({ s, onAdd, onRoute, onSelect, isAround = false }: { s: Suggestion; onAdd: () => void; onRoute?: () => void; onSelect: () => void; isAround?: boolean }) {
  const { colors } = useTheme();
  const high = s.label === 'High Priority';
  return (
    <View style={[styles.suggestion, { borderColor: colors.border }]}>
      <Pressable onPress={onSelect} style={styles.photo} accessibilityLabel={`Open ${s.school?.name}`}>
        <School size={34} color={colors.primary} />
      </Pressable>
      <View style={styles.flex}>
        <View style={styles.pillRow}>
          <Text style={[styles.rowTitle, { color: colors.text }]}>{s.school?.name}</Text>
          <Text style={[styles.rowSub, { color: colors.textMuted }]}>ID {s.school?.code}</Text>
          <Text style={[styles.pill, high ? styles.pillHigh : styles.pillEligible]}>{s.label}</Text>
        </View>
        <View style={styles.inline}>
          <MapPin size={16} color={colors.textMuted} />
          <Text style={[styles.rowSub, styles.inlineText, { color: colors.text }]}>
            {isAround
              ? `${km(s.addedMeters)} away • ${hrMin(s.addedSeconds)}${s.measure === 'road' ? '' : ' (straight line)'}`
              : `${Number(s.addedMeters) < 100 ? 'On the way' : km(s.addedMeters)} (≈ ${hrMin(s.addedSeconds)} detour${s.measure === 'road' ? '' : ', straight line'})`}
          </Text>
        </View>
        <View style={styles.inline}>
          <Target size={16} color={colors.textMuted} />
          <Text style={[styles.rowSub, styles.inlineText, { color: colors.text }]}>{high ? 'Needs SSA support' : 'Support visit open'}</Text>
        </View>
      </View>
      <View style={styles.suggestionActions}>
        <Pressable onPress={onAdd} style={[styles.outline, { borderColor: colors.primary }]} accessibilityRole="button">
          <Text style={[styles.outlineText, { color: colors.primary }]}>Add to Plan</Text>
        </Pressable>
        {onRoute ? (
          <Pressable onPress={onRoute} style={[styles.outline, { borderColor: colors.primary }]} accessibilityRole="button" accessibilityLabel={`Add ${s.school?.name} to the route`}>
            <Text style={[styles.outlineText, { color: colors.primary }]}>Add to Route</Text>
          </Pressable>
        ) : null}
      </View>
    </View>
  );
}

export function RouteDetailsScreen({
  day,
  itinerary,
  result,
  scene,
  date,
  areaLabel,
  notice,
  isBusy,
  locked,
  fieldDay,
  saved,
  onSave,
  onRecord,
  onBack,
  onToggleLock,
  settings,
  onSettings,
  onStartHere,
  onRecalculate,
  onKeepOrder,
  onMove,
  onRemove,
  onAddToRoute,
  planChanges,
  onTakePlanChanges,
  roadReportCount,
  onRoads,
  onAddToPlan,
  onDirections,
  onRefresh,
  onSelectSchool,
}: Common & {
  readonly locked: ReadonlySet<string>;
  readonly fieldDay: FieldDayState;
  readonly saved: SavedFieldDay | undefined;
  readonly onSave: () => void;
  readonly onRecord: (event: 'start' | 'arrive' | 'leave' | 'end', schoolId?: string) => void;
  readonly onBack: () => void;
  readonly onToggleLock: (id: string) => void;
  readonly onRecalculate: () => void;
  readonly onKeepOrder: () => void;
  readonly settings: DaySettings;
  readonly onSettings: (settings: DaySettings) => void;
  readonly onStartHere: () => void;
  readonly onMove: (schoolId: string, by: -1 | 1) => void;
  readonly onRemove: (schoolId: string) => void;
  readonly onAddToRoute: (schoolId: string) => void;
  /** What My Plan has changed since the route was saved. */
  readonly planChanges: readonly string[];
  readonly onTakePlanChanges: () => void;
  readonly roadReportCount: number;
  readonly onRoads: () => void;
  readonly onAddToPlan: (id: string) => void;
  readonly onDirections: () => void;
  readonly onRefresh: () => void;
}) {
  const { colors } = useTheme();
  const [tab, setTab] = useState<'itinerary' | 'map' | 'options'>('itinerary');
  const [allNearby, setAllNearby] = useState(false);
  const total = totalFigures(itinerary?.totals);
  const stops = itinerary?.stops ?? [];
  const conflicts = itinerary?.conflicts ?? [];
  const isFieldDay = fieldDay.running;
  const alerts = result?.road_alerts ?? [];
  const settingsProblem = dayProblem(settings);
  const leftOut = (result?.excluded ?? []).filter(hasPlace);
  const checkIns = new Map((saved?.stops ?? []).map((c) => [c.schoolId, c]));
  const next = stops.find((s) => s.school?.status !== 'completed' && !checkIns.get(s.school?.schoolId ?? '')?.leftAt);
  const nearby = allNearby ? day.suggestions : day.suggestions.slice(0, 1);
  return (
    <View style={[styles.flex, { backgroundColor: colors.bg }]}>
      <ScrollView contentContainerStyle={styles.page}>
        <View style={styles.titleRow}>
          <Pressable onPress={onBack} accessibilityRole="button" accessibilityLabel="Back to the planner" hitSlop={10}>
            <ArrowLeft size={26} color={colors.text} />
          </Pressable>
          <View style={styles.flex}>
            <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
              Route Details
            </Text>
            <Text style={[styles.subtitle, { color: colors.textMuted }]}>
              {longDate(date)}
              {areaLabel ? ` • ${areaLabel} District` : ''}
            </Text>
          </View>
        </View>
        {conflicts.length ? (
          <View style={[styles.banner, styles.bannerWarn]}>
            <Text style={styles.bannerTitleWarn}>This day does not fit</Text>
            {conflicts.map((c) => (
              <Text key={c} style={styles.bannerTextWarn}>
                {c}
              </Text>
            ))}
          </View>
        ) : stops.length ? (
          <View style={[styles.banner, styles.bannerOk]}>
            <CheckCircle2 size={40} color="#ffffff" fill="#16a34a" />
            <View style={styles.flex}>
              <Text style={styles.bannerTitle}>{bannerTitle(fieldDay, saved, Boolean(result?.is_recommended))}</Text>
              <Text style={styles.bannerText}>
                {isFieldDay && next
                  ? `Next: ${next.school?.name}. Mark each school as you arrive and leave; complete each visit through its usual workflow.`
                  : fieldDay.phase === 'ended'
                    ? 'Your arrival and departure times are kept with this day.'
                    : (result?.path_is_road && !result.is_recommended && result.recommendation_note) || 'An efficient and feasible route based on your planned schools, school priorities and travel time.'}
              </Text>
            </View>
          </View>
        ) : null}
        {planChanges.length > 0 && fieldDay.canSave ? (
          <View style={[styles.banner, styles.bannerWarn]}>
            <Text style={styles.bannerTitleWarn}>My Plan has changed</Text>
            {planChanges.map((c) => (
              <Text key={c} style={styles.bannerTextWarn}>
                {c}
              </Text>
            ))}
            <Pressable onPress={onTakePlanChanges} disabled={isBusy} style={[styles.outline, { borderColor: '#92400e' }]} accessibilityRole="button">
              <Text style={[styles.outlineText, { color: '#92400e' }]}>Update the Route</Text>
            </Pressable>
          </View>
        ) : null}
        {alerts.length > 0 ? (
          <Pressable onPress={onRoads} style={[styles.banner, styles.bannerWarn]} accessibilityRole="button" accessibilityLabel="Open road reports">
            <Text style={styles.bannerTitleWarn}>Reported on this road</Text>
            {alerts.map((a) => (
              <Text key={a.id} style={styles.bannerTextWarn}>
                {a.road_name}: {a.category.replace(/_/g, ' ')} ({a.verification_status})
              </Text>
            ))}
          </Pressable>
        ) : null}
        <Segment
          value={tab}
          onChange={setTab}
          options={[
            { key: 'itinerary', label: 'Itinerary', icon: <List size={20} color={tab === 'itinerary' ? '#fff' : colors.text} /> },
            { key: 'map', label: 'Map', icon: <MapIcon size={20} color={tab === 'map' ? '#fff' : colors.text} /> },
            { key: 'options', label: 'Options', icon: <SlidersHorizontal size={20} color={tab === 'options' ? '#fff' : colors.text} /> },
          ]}
        />
        <Notice text={notice} />
        <View style={[styles.figures, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          <Figure icon={<Car size={26} color={colors.text} />} value={km(total.meters)} label="Total Distance" />
          <Figure icon={<Clock size={24} color={colors.text} />} value={total.road ? hrMin(total.seconds) : '—'} label="Total Travel" />
          <Figure icon={<School size={24} color={colors.text} />} value={hrMin((itinerary?.totals?.visitMinutes ?? 0) * 60).replace(' min', ' min')} label="Visit Time" />
          <Figure icon={<CalendarDays size={24} color={colors.text} />} value={String(itinerary?.totals?.selected ?? 0)} label="Visits" />
        </View>
        {tab === 'map' ? (
          <View style={[styles.mapCard, { borderColor: colors.border }]}>
            <RouteMapView scene={scene} onSelect={onSelectSchool} otherwise="Your route is in List View." />
          </View>
        ) : null}
        {tab === 'itinerary' ? (
          <View style={[styles.card, { backgroundColor: colors.surface, borderColor: colors.border }]}>
            <View style={styles.inline}>
              <ArrowDownUp size={22} color={colors.text} />
              <Text style={[styles.sectionTitle, { color: colors.text }]}>{fieldDay.phase === 'unsaved' && result?.is_recommended ? 'Visit Sequence (Recommended)' : 'Visit Sequence'}</Text>
            </View>
            {result?.start_label ? (
              <Text style={[styles.rowSub, { color: colors.text }]}>
                Leave {result.start_label} at {result.work_start}
              </Text>
            ) : null}
            {stops.map((s, i) => {
              const f = legFigures(s.leg);
              const from = i === 0 ? 'From Start' : `From ${i}`;
              const recommended = s.kind === 'recommended';
              const done = s.school?.status === 'completed';
              return (
                <Pressable key={s.school?.schoolId} onPress={() => s.school && onSelectSchool(s.school.schoolId)} style={styles.stop} accessibilityRole="button">
                  <View style={styles.timeline}>
                    <View style={[styles.dot, { backgroundColor: done ? PIN_TONES.completed : recommended ? PIN_TONES.suggested : PIN_TONES.planned }]}>
                      <Text style={styles.dotText}>{s.order}</Text>
                    </View>
                    {i < stops.length - 1 ? <View style={[styles.rail, { backgroundColor: colors.border }]} /> : null}
                  </View>
                  <View style={styles.flex}>
                    <View style={styles.pillRow}>
                      <Text style={[styles.rowTitle, { color: colors.text }]}>{s.school?.name}</Text>
                      <Text style={[styles.pill, done ? styles.pillDone : recommended ? styles.pillRecommended : styles.pillEligible]}>
                        {done ? 'Completed' : recommended ? 'Recommended' : 'Planned'}
                      </Text>
                    </View>
                    <View style={styles.inline}>
                      <Clock size={16} color={colors.textMuted} />
                      <Text style={[styles.rowSub, { color: colors.text }]}>
                        Visit: {s.visitMinutes} min · Arrive {s.arrival}
                      </Text>
                    </View>
                    <View style={styles.inline}>
                      <Car size={16} color={colors.textMuted} />
                      <Text style={[styles.rowSub, { color: colors.text }]}>
                        {f ? `${from}: ${km(f.meters)}${f.road ? ` • ${hrMin(f.seconds)}` : ' (straight line)'}` : 'First stop of the day'}
                      </Text>
                    </View>
                    {s.conflict ? <Text style={[styles.rowSub, { color: '#b91c1c' }]}>{s.conflict}</Text> : null}
                    {fieldDay.phase === 'started' || fieldDay.phase === 'ended' ? (
                      <StopCheckInRow
                        checkIn={checkIns.get(s.school?.schoolId ?? '')}
                        running={isFieldDay}
                        busy={isBusy}
                        onArrive={() => s.school && onRecord('arrive', s.school.schoolId)}
                        onLeave={() => s.school && onRecord('leave', s.school.schoolId)}
                      />
                    ) : null}
                  </View>
                  <ChevronRight size={22} color={colors.text} />
                </Pressable>
              );
            })}
            {result?.return_arrival ? (
              <View>
                <Text style={[styles.rowTitle, { color: colors.text }]}>
                  Back at {result.end_label || 'the start'} {result.return_arrival}
                </Text>
                {result.return_leg_meters ? (
                  <Text style={[styles.rowSub, { color: colors.text }]}>
                    {km(result.return_leg_meters)} • {hrMin(result.return_leg_seconds ?? 0)}
                  </Text>
                ) : null}
                {result.return_conflict ? <Text style={[styles.rowSub, { color: '#b91c1c' }]}>{result.return_conflict}</Text> : null}
              </View>
            ) : null}
            {leftOut.map((x) => (
              <View key={x.school_id} style={[styles.listRow, { borderColor: colors.border }]}>
                <View style={styles.flex}>
                  <Text style={[styles.rowTitle, { color: colors.text }]}>{x.school_name}</Text>
                  <Text style={[styles.rowSub, { color: '#92400e' }]}>Not on the route: {x.reason}</Text>
                </View>
                {fieldDay.canSave && x.reason_code === LEFT_BY_CHOICE ? (
                  <Pressable onPress={() => onAddToRoute(x.school_id)} disabled={isBusy} style={[styles.outline, { borderColor: colors.primary }]} accessibilityRole="button" accessibilityLabel={`Add ${x.school_name} back`}>
                    <Text style={[styles.outlineText, { color: colors.primary }]}>Add Back</Text>
                  </Pressable>
                ) : null}
              </View>
            ))}
            {(itinerary?.unplaced ?? []).map((p) => (
              <Text key={p.schoolId} style={[styles.rowSub, { color: '#92400e' }]}>
                {p.name} has no usable location and is not on the route; it stays on your plan.
              </Text>
            ))}
          </View>
        ) : null}
        {tab === 'options' ? (
          <View style={[styles.card, { backgroundColor: colors.surface, borderColor: colors.border }]}>
            {fieldDay.canSave ? (
              <>
                <Text style={[styles.sectionTitle, { color: colors.text }]}>Plan the day</Text>
                <DaySettingsForm settings={settings} result={result} isBusy={isBusy} onChange={onSettings} onStartHere={onStartHere} />
                <Text style={[styles.sectionTitle, { color: colors.text }]}>Order of the schools</Text>
                <Text style={[styles.rowSub, { color: colors.textMuted }]}>Move a school, keep it in its place, or take it off the route. It stays on your plan.</Text>
                <OrderList result={result} locked={locked} isBusy={isBusy} onMove={onMove} onToggleLock={onToggleLock} onRemove={onRemove} />
              </>
            ) : (
              <Text style={[styles.rowSub, { color: colors.textMuted }]}>The saved route is kept as it was when the field day started.</Text>
            )}
            {settingsProblem ? <Text style={[styles.rowSub, { color: '#b91c1c' }]}>{settingsProblem}</Text> : null}
            <View style={styles.buttons}>
              {fieldDay.canSave ? (
                <Pressable onPress={onKeepOrder} disabled={isBusy} style={[styles.outlineWide, styles.flex]} accessibilityRole="button">
                  <Text style={[styles.outlineText, { color: colors.primary }]}>Time My Order</Text>
                </Pressable>
              ) : null}
              <Pressable onPress={onRecalculate} disabled={isBusy} style={[styles.primarySmall, styles.flex, { backgroundColor: colors.primary }]} accessibilityRole="button">
                <Text style={styles.primaryText}>{isBusy ? 'Working…' : isFieldDay ? 'Re-order What Is Left' : 'Optimise Route'}</Text>
              </Pressable>
            </View>
            {fieldDay.canSave ? (
              <Pressable onPress={onSave} disabled={isBusy || !stops.length} style={styles.outlineWide} accessibilityRole="button">
                <Save size={20} color="#0f172a" />
                <Text style={[styles.outlineText, { color: colors.primary }]}>{fieldDay.phase === 'saved' ? `Save Plan (saved ${dayClock(saved?.savedAt ?? '')})` : 'Save Plan'}</Text>
              </Pressable>
            ) : null}
            <Pressable onPress={onRoads} style={styles.outlineWide} accessibilityRole="button">
              <TriangleAlert size={20} color="#0f172a" />
              <Text style={[styles.outlineText, { color: colors.primary }]}>Road Reports ({roadReportCount})</Text>
            </Pressable>
            {isFieldDay ? (
              <Pressable onPress={onRefresh} style={styles.outlineWide} accessibilityRole="button">
                <Text style={[styles.outlineText, { color: colors.primary }]}>Refresh completed visits</Text>
              </Pressable>
            ) : null}
          </View>
        ) : null}
        <View style={[styles.card, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          <View style={styles.headerRow}>
            <View style={styles.inline}>
              <Star size={22} color="#f59e0b" fill="#f59e0b" />
              <Text style={[styles.sectionTitle, { color: colors.text }]}>Schools Near My Route</Text>
            </View>
            {day.suggestions.length > 1 ? (
              <Pressable onPress={() => setAllNearby(!allNearby)} accessibilityRole="button">
                <Text style={[styles.link, { color: colors.text }]}>{allNearby ? 'Show fewer' : 'View All →'}</Text>
              </Pressable>
            ) : null}
          </View>
          {nearby.length === 0 ? <Text style={[styles.rowSub, { color: colors.textMuted }]}>No eligible schools near this route.</Text> : null}
          {nearby.map((s) => (
            <SuggestionRow key={s.school?.schoolId} s={s} onAdd={() => s.school && onAddToPlan(s.school.schoolId)} onRoute={fieldDay.canSave && stops.length > 0 ? () => s.school && onAddToRoute(s.school.schoolId) : undefined} onSelect={() => s.school && onSelectSchool(s.school.schoolId)} />
          ))}
        </View>
      </ScrollView>
      <View style={[styles.footer, { backgroundColor: colors.surface, borderColor: colors.border }]}>
        <Pressable onPress={onDirections} disabled={!stops.length} style={[styles.outlineWide, styles.flex]} accessibilityRole="button">
          <Navigation size={22} color="#0f172a" fill="#0f172a" />
          <Text style={styles.outlineDark}>Get Directions</Text>
        </Pressable>
        <FieldDayButton fieldDay={fieldDay} saved={saved} busy={isBusy} hasStops={stops.length > 0} onSave={onSave} onRecord={onRecord} />
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  checkIns: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 8, marginTop: 6 },
  checkInTimes: { fontFamily: fonts.semibold, fontSize: 13, color: '#15803d' },
  checkInButton: { borderWidth: 2, borderRadius: 10, paddingHorizontal: 12, paddingVertical: 4 },
  checkInText: { fontFamily: fonts.semibold, fontSize: 13 },
  ended: { backgroundColor: '#15803d' },
  flex: { flex: 1 },
  page: { padding: spacing.lg, gap: spacing.md, paddingBottom: spacing.xxl * 2 },
  titleRow: { flexDirection: 'row', alignItems: 'center', gap: spacing.md },
  title: { fontFamily: fonts.bold, fontSize: 24 },
  subtitle: { fontFamily: fonts.regular, fontSize: 15, marginTop: 2 },
  pickers: { flexDirection: 'row', gap: spacing.sm },
  segment: { flexDirection: 'row', borderWidth: 1, borderRadius: radius.md, padding: 4, gap: 4 },
  segmentItem: { flex: 1, flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 8, minHeight: 46, borderRadius: radius.sm },
  segmentText: { fontFamily: fonts.semibold, fontSize: 16 },
  notice: { fontFamily: fonts.regular, fontSize: 13, borderWidth: 1, borderRadius: radius.sm, padding: spacing.sm },
  mapCard: { height: 420, borderRadius: radius.lg, borderWidth: 1, overflow: 'hidden' },
  routeCard: {
    position: 'absolute',
    right: 10,
    top: 10,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: '#fff',
    borderRadius: 14,
    paddingVertical: 8,
    paddingHorizontal: 12,
    shadowColor: '#0f172a',
    shadowOpacity: 0.18,
    shadowRadius: 8,
    shadowOffset: { width: 0, height: 2 },
    elevation: 4,
  },
  routeCardTitle: { fontFamily: fonts.semibold, fontSize: 15 },
  routeCardSub: { fontFamily: fonts.semibold, fontSize: 15, color: '#0f172a' },
  card: { borderWidth: 1, borderRadius: radius.lg, padding: spacing.md, gap: spacing.sm },
  figures: { flexDirection: 'row', borderWidth: 1, borderRadius: radius.lg, paddingVertical: spacing.md },
  figure: { flex: 1, alignItems: 'center', gap: 2, paddingHorizontal: 2 },
  figureValue: { fontFamily: fonts.bold, fontSize: 17, textAlign: 'center' },
  figureLabel: { fontFamily: fonts.regular, fontSize: 13, textAlign: 'center' },
  measure: { fontFamily: fonts.regular, fontSize: 12, textAlign: 'center' },
  primary: { flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 10, minHeight: 56, borderRadius: radius.md },
  primarySmall: { flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 8, minHeight: 52, borderRadius: radius.md },
  primaryText: { fontFamily: fonts.semibold, fontSize: 17, color: '#fff' },
  listRow: { flexDirection: 'row', alignItems: 'center', gap: spacing.md, paddingVertical: spacing.sm, borderBottomWidth: StyleSheet.hairlineWidth },
  dot: { width: 34, height: 34, borderRadius: 17, alignItems: 'center', justifyContent: 'center' },
  dotText: { fontFamily: fonts.bold, fontSize: 15, color: '#fff' },
  rowTitle: { fontFamily: fonts.semibold, fontSize: 16, flexShrink: 1 },
  rowSub: { fontFamily: fonts.regular, fontSize: 14 },
  sectionTitle: { fontFamily: fonts.semibold, fontSize: 18 },
  stop: { flexDirection: 'row', alignItems: 'flex-start', gap: spacing.md, paddingVertical: spacing.sm },
  timeline: { alignItems: 'center', alignSelf: 'stretch' },
  rail: { width: 2, flex: 1, marginTop: 2 },
  pillRow: { flexDirection: 'row', alignItems: 'center', flexWrap: 'wrap', gap: 8 },
  pill: { fontFamily: fonts.medium, fontSize: 13, paddingHorizontal: 10, paddingVertical: 3, borderRadius: radius.pill, overflow: 'hidden' },
  pillEligible: { backgroundColor: '#dcfce7', color: '#166534' },
  pillRecommended: { backgroundColor: '#ffedd5', color: '#c2410c' },
  pillDone: { backgroundColor: '#15803d', color: '#fff' },
  pillHigh: { backgroundColor: '#ede9fe', color: '#6d28d9' },
  inline: { flexDirection: 'row', alignItems: 'center', gap: 8, marginTop: 2, flexShrink: 1 },
  inlineText: { flexShrink: 1 },
  banner: { flexDirection: 'row', alignItems: 'center', gap: spacing.md, borderRadius: radius.lg, padding: spacing.md, borderWidth: 1 },
  bannerOk: { backgroundColor: '#dcfce7', borderColor: '#bbf7d0' },
  suggestionActions: { gap: 6 },
  bannerWarn: { backgroundColor: '#fffbeb', borderColor: '#fcd34d', flexDirection: 'column', alignItems: 'flex-start' },
  bannerTitle: { fontFamily: fonts.semibold, fontSize: 19, color: '#166534' },
  bannerText: { fontFamily: fonts.regular, fontSize: 14, color: '#0f172a', marginTop: 2 },
  bannerTitleWarn: { fontFamily: fonts.semibold, fontSize: 17, color: '#92400e' },
  bannerTextWarn: { fontFamily: fonts.regular, fontSize: 14, color: '#92400e' },
  headerRow: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between' },
  link: { fontFamily: fonts.semibold, fontSize: 15 },
  suggestion: { flexDirection: 'row', alignItems: 'center', gap: spacing.sm, borderTopWidth: StyleSheet.hairlineWidth, paddingTop: spacing.sm },
  photo: { width: 72, height: 72, borderRadius: 10, backgroundColor: '#dbeafe', alignItems: 'center', justifyContent: 'center' },
  outline: { borderWidth: 2, borderRadius: radius.md, paddingHorizontal: 14, minHeight: 44, justifyContent: 'center' },
  outlineWide: { flexDirection: 'row', gap: 8, borderWidth: 1.5, borderColor: '#cbd5e1', borderRadius: radius.md, minHeight: 52, alignItems: 'center', justifyContent: 'center', backgroundColor: '#fff' },
  outlineText: { fontFamily: fonts.semibold, fontSize: 15 },
  outlineDark: { fontFamily: fonts.semibold, fontSize: 17, color: '#0f172a' },
  buttons: { flexDirection: 'row', gap: spacing.sm, marginTop: spacing.sm },
  nearBanner: { backgroundColor: '#eff6ff', borderColor: '#bfdbfe', borderWidth: 1, borderRadius: radius.lg, padding: spacing.md, gap: 6 },
  nearTitle: { fontFamily: fonts.semibold, fontSize: 16, color: '#0f172a' },
  nearText: { fontFamily: fonts.regular, fontSize: 14, color: '#1e293b' },
  nearButton: { alignSelf: 'flex-start', borderWidth: 1.5, borderRadius: radius.sm, paddingHorizontal: 14, minHeight: 40, justifyContent: 'center', marginTop: 4 },
  footer: { flexDirection: 'row', gap: spacing.sm, padding: spacing.md, borderTopWidth: 1 },
});

function bannerTitle(fieldDay: FieldDayState, saved: SavedFieldDay | undefined, isRecommended: boolean): string {
  if (fieldDay.phase === 'started') return `Field day started ${dayClock(saved?.startedAt ?? '')}`;
  if (fieldDay.phase === 'ended') return `Field day ended ${dayClock(saved?.endedAt ?? '')}`;
  if (fieldDay.phase === 'saved') return `Your saved field day (${dayClock(saved?.savedAt ?? '')})`;
  return isRecommended ? 'Recommended Field Day' : 'Your Field Day';
}

/** The footer's field-day button: Start (today), Save Plan (another day), End, or the day's end. */
function FieldDayButton({
  fieldDay,
  saved,
  busy,
  hasStops,
  onSave,
  onRecord,
}: {
  readonly fieldDay: FieldDayState;
  readonly saved: SavedFieldDay | undefined;
  readonly busy: boolean;
  readonly hasStops: boolean;
  readonly onSave: () => void;
  readonly onRecord: (event: 'start' | 'end') => void;
}) {
  const { colors } = useTheme();
  if (fieldDay.phase === 'ended') {
    return (
      <View style={[styles.primarySmall, styles.flex, styles.ended]} accessibilityRole="text">
        <CheckCircle2 size={20} color="#fff" />
        <Text style={styles.primaryText}>Ended {dayClock(saved?.endedAt ?? '')}</Text>
      </View>
    );
  }
  const [label, action, icon] = fieldDay.running
    ? (['End Field Day', () => onRecord('end'), <CheckCircle2 key="end" size={20} color="#fff" />] as const)
    : fieldDay.canStart
      ? (['Start Field Day', () => onRecord('start'), <Play key="start" size={20} color="#fff" fill="#fff" />] as const)
      : (['Save Plan', onSave, <Save key="save" size={20} color="#fff" />] as const);
  return (
    <Pressable onPress={action} disabled={busy || !hasStops} style={[styles.primarySmall, styles.flex, { backgroundColor: colors.primary }]} accessibilityRole="button">
      {icon}
      <Text style={styles.primaryText}>{busy ? 'Working…' : label}</Text>
    </Pressable>
  );
}

/** A stop's arrival and departure on a started day, and its buttons while the day runs. */
function StopCheckInRow({
  checkIn,
  running,
  busy,
  onArrive,
  onLeave,
}: {
  readonly checkIn: StopCheckIn | undefined;
  readonly running: boolean;
  readonly busy: boolean;
  readonly onArrive: () => void;
  readonly onLeave: () => void;
}) {
  const { colors } = useTheme();
  const tone = { borderColor: colors.primary };
  const text = { color: colors.primary };
  const times = [checkIn?.arrivedAt ? `Arrived ${dayClock(checkIn.arrivedAt)}` : '', checkIn?.leftAt ? `Left ${dayClock(checkIn.leftAt)}` : '']
    .filter(Boolean)
    .join(' · ');
  return (
    <View style={styles.checkIns}>
      {times ? <Text style={styles.checkInTimes}>{times}</Text> : null}
      {running && !checkIn?.arrivedAt ? (
        <Pressable onPress={onArrive} disabled={busy} style={[styles.checkInButton, tone]} accessibilityRole="button" accessibilityLabel="Arrived">
          <Text style={[styles.checkInText, text]}>Arrived</Text>
        </Pressable>
      ) : null}
      {running && checkIn?.arrivedAt && !checkIn.leftAt ? (
        <Pressable onPress={onLeave} disabled={busy} style={[styles.checkInButton, tone]} accessibilityRole="button" accessibilityLabel="Leaving">
          <Text style={[styles.checkInText, text]}>Leaving</Text>
        </Pressable>
      ) : null}
    </View>
  );
}
