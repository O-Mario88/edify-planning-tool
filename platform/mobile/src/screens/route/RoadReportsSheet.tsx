/**
 * Road reports in the app: what is open on the roads, a form to report a
 * problem, and for a reviewer Confirm and Road is open, as on the website.
 * The gateway decides who reviews (routeplan.MayReview).
 */
import { useState } from 'react';
import { Modal, Pressable, StyleSheet, Text, View } from 'react-native';
import { X } from 'lucide-react-native';

import { useSession } from '../../auth/SessionContext';
import { fonts, radius, spacing, useTheme } from '../../theme';
import { DropdownLayer } from '../../ui/Dropdown';
import { FormScroll } from '../../ui/FormScroll';
import { useOverPage } from '../../ui/overPage';
import { Field, locate, messageOf } from './LocationReportParts';
import { Choose } from './RouteOptions';
import { dayClock } from './routeData';
import { ROAD_IMPACTS, ROAD_PROBLEMS, SMART_ROUTE, usualImpact } from './smartRoute';
import type { LatLng, RoadReport, SmartStop } from './smartRoute';

/** How far around its place a report warns, and for how long, as on the website. */
const RADIUS_METERS = 1500;
const EXPIRES_HOURS = 72;
const HERE = 'here';

interface RoadReportsSheetProps {
  readonly reports: readonly RoadReport[];
  readonly mayReview: boolean;
  readonly stops: readonly SmartStop[];
  readonly onClose: () => void;
  readonly onChanged: (reports: RoadReport[], said: string) => void;
}

const labelOf = (choices: readonly { value: string; label: string }[], value: string) => choices.find((c) => c.value === value)?.label ?? value.replace(/_/g, ' ');

export function RoadReportsSheet({ reports, mayReview, stops, onClose, onChanged }: RoadReportsSheetProps) {
  const { colors } = useTheme();
  const { api } = useSession();
  useOverPage(true);
  const [road, setRoad] = useState('');
  const [problem, setProblem] = useState('road_closed');
  const [impact, setImpact] = useState(usualImpact('road_closed'));
  const [place, setPlace] = useState(HERE);
  const [notes, setNotes] = useState('');
  const [isBusy, setIsBusy] = useState(false);
  const [error, setError] = useState('');

  const work = async (task: () => Promise<void>, fallback: string) => {
    setIsBusy(true);
    setError('');
    try {
      await task();
    } catch (cause) {
      setError(messageOf(cause, fallback));
    } finally {
      setIsBusy(false);
    }
  };

  const send = () =>
    work(async () => {
      const at: LatLng = stops.find((s) => s.school_id === place)?.point ?? (await locate());
      const { report } = await api.json<{ report: RoadReport }>(`${SMART_ROUTE}/road-conditions`, {
        road_name: road.trim(), category: problem, impact_level: impact, notes: notes.trim(), lat: at.lat, lng: at.lng, radius_meters: RADIUS_METERS, expires_hours: EXPIRES_HOURS,
      });
      setRoad('');
      setNotes('');
      onChanged([report, ...reports], `Your report on ${report.road_name} is filed. It is unverified until a reviewer confirms it.`);
    }, 'The report could not be sent. Please try again.');

  const review = (report: RoadReport, status: 'verified' | 'resolved') =>
    work(async () => {
      await api.json(`${SMART_ROUTE}/road-conditions/${encodeURIComponent(report.id)}/verify`, { status });
      if (status === 'verified') onChanged(reports.map((r) => (r.id === report.id ? { ...r, verification_status: status } : r)), `The report on ${report.road_name} is confirmed.`);
      else onChanged(reports.filter((r) => r.id !== report.id), `The report on ${report.road_name} is cleared.`);
    }, 'The report could not be updated. Please try again.');

  const canSend = !isBusy && road.trim() !== '';
  return (
    // Not a slide: the layer the choices drop down in is measured as the window opens, where it is then.
    <Modal visible animationType="fade" onRequestClose={onClose}>
      <DropdownLayer>
        <View style={[styles.root, { backgroundColor: colors.bg }]}>
          <View style={[styles.header, { borderColor: colors.border, backgroundColor: colors.surface }]}>
            <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
              Road Reports
            </Text>
            <Pressable onPress={onClose} accessibilityRole="button" accessibilityLabel="Close road reports" hitSlop={10}>
              <X size={24} color={colors.text} />
            </Pressable>
          </View>
          <FormScroll contentContainerStyle={styles.body} keyboardShouldPersistTaps="handled">
            {error ? <Text style={styles.error} accessibilityRole="alert">{error}</Text> : null}
            <Text style={[styles.sectionTitle, { color: colors.text }]}>Open reports ({reports.length})</Text>
            <Text style={[styles.small, { color: colors.textMuted }]}>
              {mayReview ? 'Confirm a report you have checked, or clear it once the road is open.' : 'A Program Lead or Country Director confirms these reports and clears them once the road is open.'}
            </Text>
            {reports.length === 0 ? <Text style={[styles.small, { color: colors.text }]}>No road reports are open.</Text> : null}
            {reports.map((report) => (
              <View key={report.id} style={[styles.card, { borderColor: colors.border, backgroundColor: colors.surface }]}>
                <Text style={[styles.road, { color: colors.text }]}>{report.road_name}</Text>
                <Text style={[styles.small, { color: colors.textMuted }]}>
                  {labelOf(ROAD_PROBLEMS, report.category)} · {labelOf(ROAD_IMPACTS, report.impact_level)} · {report.verification_status}
                </Text>
                <Text style={[styles.small, { color: colors.textMuted }]}>
                  Reported{report.reported_by_name ? ` by ${report.reported_by_name}` : ''} at {dayClock(report.reported_at)}
                </Text>
                {report.notes ? <Text style={[styles.small, { color: colors.text }]}>{report.notes}</Text> : null}
                {mayReview ? (
                  <View style={styles.row}>
                    {report.verification_status === 'verified' ? null : (
                      <Pressable onPress={() => void review(report, 'verified')} disabled={isBusy} style={[styles.button, { backgroundColor: colors.primary, borderColor: colors.primary }]} accessibilityRole="button">
                        <Text style={[styles.buttonText, { color: '#fff' }]}>Confirm Report</Text>
                      </Pressable>
                    )}
                    <Pressable onPress={() => void review(report, 'resolved')} disabled={isBusy} style={[styles.button, { borderColor: colors.primary }]} accessibilityRole="button">
                      <Text style={[styles.buttonText, { color: colors.primary }]}>Road Is Open</Text>
                    </Pressable>
                  </View>
                ) : null}
              </View>
            ))}
            <Text style={[styles.sectionTitle, { color: colors.text }]}>Report a road problem</Text>
            <Field label="Road or bridge name" value={road} onChange={setRoad} placeholder="Such as the bridge before the market" maxLength={120} />
            <Choose
              label="Problem"
              value={problem}
           
              choices={ROAD_PROBLEMS}
              onChange={(next) => {
                setProblem(next);
                setImpact(usualImpact(next));
              }}
            />
            <Choose label="Effect on travel" value={impact} choices={ROAD_IMPACTS} onChange={setImpact} />
            <Choose
              label="Where it is"
              value={place}
           
              choices={[{ value: HERE, label: 'Where I am now (GPS)' }, ...stops.filter((s) => s.point).map((s) => ({ value: s.school_id, label: `Near ${s.school_name}` }))]}
              onChange={setPlace}
            />
            <Field label="Notes" value={notes} onChange={setNotes} multiline maxLength={500} placeholder="A way round, or what to watch for" />
            <Pressable onPress={() => void send()} disabled={!canSend} style={[styles.send, { backgroundColor: colors.primary, opacity: canSend ? 1 : 0.6 }]} accessibilityRole="button">
              <Text style={[styles.buttonText, { color: '#fff' }]}>{isBusy ? 'Working…' : 'Send Report'}</Text>
            </Pressable>
          </FormScroll>
        </View>
      </DropdownLayer>
    </Modal>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  header: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', paddingHorizontal: spacing.lg, paddingTop: 48, paddingBottom: 14, borderBottomWidth: 1 },
  title: { fontFamily: fonts.bold, fontSize: 20 },
  body: { padding: spacing.lg, gap: spacing.sm, paddingBottom: spacing.xxl * 2 },
  sectionTitle: { fontFamily: fonts.semibold, fontSize: 17, marginTop: spacing.sm },
  small: { fontFamily: fonts.regular, fontSize: 14 },
  error: { fontFamily: fonts.medium, fontSize: 14, color: '#b91c1c' },
  card: { borderWidth: 1, borderRadius: radius.md, padding: spacing.md, gap: 4 },
  road: { fontFamily: fonts.semibold, fontSize: 16 },
  row: { flexDirection: 'row', flexWrap: 'wrap', gap: 8, marginTop: 6 },
  button: { borderWidth: 1.5, borderRadius: radius.sm, minHeight: 44, paddingHorizontal: 14, alignItems: 'center', justifyContent: 'center' },
  buttonText: { fontFamily: fonts.semibold, fontSize: 15 },
  send: { minHeight: 52, borderRadius: radius.md, alignItems: 'center', justifyContent: 'center', marginTop: spacing.sm },
});
