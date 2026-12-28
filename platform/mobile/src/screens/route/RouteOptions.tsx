/**
 * Route Details' Options: what the day is worked out with (start, hours,
 * visit length, vehicle, kind of route) and its order (move, keep in place,
 * take off), the same choices the website's planner gives.
 */
import { Pressable, StyleSheet, Switch, Text, View } from 'react-native';
import { ArrowDown, ArrowUp, Lock, X } from 'lucide-react-native';

import { fonts, radius, spacing, useTheme } from '../../theme';
import { Select } from '../../ui/Select';
import { MODES, TRANSPORTS, dayProblem, office, timeChoices, visitChoices } from './smartRoute';
import type { DaySettings, RouteMode, SmartResult, StartChoice, Transport } from './smartRoute';

/** A field with its name above it. */
export function Choose({ label, value, choices, onChange, isDisabled = false }: { readonly label: string; readonly value: string; readonly choices: readonly { value: string; label: string }[]; readonly onChange: (value: string) => void; readonly isDisabled?: boolean }) {
  const { colors } = useTheme();
  return (
    <View style={styles.field}>
      <Text style={[styles.label, { color: colors.text }]}>{label}</Text>
      <Select label={label} value={value} placeholder={label} hasEmptyChoice={false} choices={choices} onChange={onChange} isDisabled={isDisabled} />
    </View>
  );
}

interface DaySettingsFormProps {
  readonly settings: DaySettings;
  readonly result: SmartResult | null;
  readonly isBusy: boolean;
  readonly onChange: (settings: DaySettings) => void;
  /** Start from where the phone is: it is asked for only when this is chosen. */
  readonly onStartHere: () => void;
}

/** The day's settings; they take effect when the route is next worked out. */
export function DaySettingsForm({ settings, result, isBusy, onChange, onStartHere }: DaySettingsFormProps) {
  const { colors } = useTheme();
  const place = office();
  const problem = dayProblem(settings);
  const starts: { value: StartChoice; label: string }[] = [
    { value: 'first_school', label: 'The first school' },
    ...(place ? [{ value: 'office' as const, label: place.label }] : []),
    { value: 'gps', label: 'Where I am now (GPS)' },
    ...(settings.start === 'saved' ? [{ value: 'saved' as const, label: settings.startLabel }] : []),
  ];
  const onStart = (value: string) => {
    if (value === 'gps') onStartHere();
    else if (value === 'office' && place) onChange({ ...settings, start: 'office', startPoint: place.point, startLabel: place.label });
    else if (value === 'first_school') onChange({ ...settings, start: 'first_school', startPoint: null, startLabel: '', returnToStart: false });
  };
  const canReturn = settings.start !== 'first_school';
  return (
    <View style={styles.form}>
      <Choose label="Start from" value={settings.start} choices={starts} onChange={onStart} isDisabled={isBusy} />
      <View style={styles.switchRow}>
        <View style={styles.flex}>
          <Text style={[styles.label, { color: canReturn ? colors.text : colors.textMuted }]}>Return to the start</Text>
          {canReturn ? null : <Text style={[styles.small, { color: colors.textMuted }]}>Choose a start other than the first school.</Text>}
        </View>
        <Switch
          value={settings.returnToStart}
          disabled={!canReturn || isBusy}
          onValueChange={(returnToStart) => onChange({ ...settings, returnToStart })}
          accessibilityLabel="Return to the start"
          trackColor={{ true: colors.primary }}
        />
      </View>
      <View style={styles.pair}>
        <Choose label="Work start" value={settings.workStart} choices={timeChoices(settings.workStart)} onChange={(workStart) => onChange({ ...settings, workStart })} isDisabled={isBusy} />
        <Choose label="Work end" value={settings.workEnd} choices={timeChoices(settings.workEnd)} onChange={(workEnd) => onChange({ ...settings, workEnd })} isDisabled={isBusy} />
      </View>
      {problem ? <Text style={styles.problem} accessibilityRole="alert">{problem}</Text> : null}
      <View style={styles.pair}>
        <Choose label="Visit length" value={String(settings.visitMinutes)} choices={visitChoices(settings.visitMinutes)} onChange={(n) => onChange({ ...settings, visitMinutes: Number(n) })} isDisabled={isBusy} />
        <Choose label="Vehicle" value={settings.transport} choices={TRANSPORTS} onChange={(transport) => onChange({ ...settings, transport: transport as Transport })} isDisabled={isBusy} />
      </View>
      {result?.transport_note ? <Text style={[styles.small, { color: colors.textMuted }]}>{result.transport_note}</Text> : null}
      <Choose label="Kind of route" value={settings.mode} choices={MODES} onChange={(mode) => onChange({ ...settings, mode: mode as RouteMode })} isDisabled={isBusy} />
    </View>
  );
}

interface OrderListProps {
  readonly result: SmartResult | null;
  readonly locked: ReadonlySet<string>;
  readonly isBusy: boolean;
  readonly onMove: (schoolId: string, by: -1 | 1) => void;
  readonly onToggleLock: (schoolId: string) => void;
  readonly onRemove: (schoolId: string) => void;
}

/** The route's order, each school with its controls. */
export function OrderList({ result, locked, isBusy, onMove, onToggleLock, onRemove }: OrderListProps) {
  const { colors } = useTheme();
  const stops = result?.stops ?? [];
  const button = (label: string, icon: React.ReactNode, onPress: () => void, isDisabled: boolean, isOn = false) => (
    <Pressable
      onPress={onPress}
      disabled={isDisabled}
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityState={{ disabled: isDisabled, selected: isOn }}
      style={[styles.tool, { borderColor: isOn ? colors.primary : colors.border, opacity: isDisabled ? 0.4 : 1 }]}
    >
      {icon}
    </Pressable>
  );
  return (
    <View>
      {stops.map((s, i) => {
        const isLocked = locked.has(s.school_id);
        return (
          <View key={s.school_id} style={[styles.row, { borderColor: colors.border }]}>
            <Text style={[styles.name, { color: colors.text }]}>
              {s.order}. {s.school_name}
            </Text>
            <View style={styles.tools}>
              {button(`Move ${s.school_name} up`, <ArrowUp size={20} color={colors.text} />, () => onMove(s.school_id, -1), isBusy || i === 0)}
              {button(`Move ${s.school_name} down`, <ArrowDown size={20} color={colors.text} />, () => onMove(s.school_id, 1), isBusy || i === stops.length - 1)}
              {button(isLocked ? `Let ${s.school_name} move` : `Keep ${s.school_name} in its place`, <Lock size={20} color={isLocked ? colors.primary : colors.textMuted} />, () => onToggleLock(s.school_id), isBusy, isLocked)}
              {button(`Take ${s.school_name} off the route`, <X size={20} color="#b91c1c" />, () => onRemove(s.school_id), isBusy || stops.length === 1)}
            </View>
          </View>
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  flex: { flex: 1 },
  form: { gap: spacing.md },
  field: { flex: 1, gap: 4 },
  label: { fontFamily: fonts.semibold, fontSize: 14 },
  small: { fontFamily: fonts.regular, fontSize: 13 },
  problem: { fontFamily: fonts.medium, fontSize: 14, color: '#b91c1c' },
  pair: { flexDirection: 'row', gap: spacing.sm },
  switchRow: { flexDirection: 'row', alignItems: 'center', gap: spacing.md, minHeight: 44 },
  row: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: spacing.sm, paddingVertical: spacing.sm, borderBottomWidth: StyleSheet.hairlineWidth },
  name: { fontFamily: fonts.semibold, fontSize: 15, flexGrow: 1, flexBasis: 140, flexShrink: 1 },
  tools: { flexDirection: 'row', gap: 6 },
  tool: { width: 44, height: 44, borderWidth: 1, borderRadius: radius.sm, alignItems: 'center', justifyContent: 'center' },
});
