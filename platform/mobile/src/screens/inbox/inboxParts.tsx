/** What the Messages and Notifications screens share: the header, buttons, pills and pager. */
import type { ReactNode } from 'react';
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from 'react-native';
import { ChevronLeft } from 'lucide-react-native';

import { useBackStep } from '../../shell/back';
import { fonts, radius, toneColors, useTheme } from '../../theme';

export function InboxHeader({ eyebrow, title, description, children }: { readonly eyebrow: string; readonly title: string; readonly description: string; readonly children?: ReactNode }) {
  const { colors } = useTheme();
  return (
    <View style={styles.header}>
      <Text style={[styles.eyebrow, { color: colors.eyebrow }]}>{eyebrow}</Text>
      <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
        {title}
      </Text>
      <Text style={[styles.text, { color: colors.textMuted }]}>{description}</Text>
      {children ? <View style={styles.buttons}>{children}</View> : null}
    </View>
  );
}

export function BackLink({ label, onPress }: { readonly label: string; readonly onPress: () => void }) {
  const { colors } = useTheme();
  useBackStep(onPress);
  return (
    <Pressable onPress={onPress} accessibilityRole="link" hitSlop={8} style={styles.back}>
      <ChevronLeft size={16} color={colors.link} />
      <Text style={[styles.backText, { color: colors.link }]}>{label}</Text>
    </Pressable>
  );
}

interface InboxButtonProps {
  readonly label: string;
  readonly onPress: () => void;
  readonly isPrimary?: boolean;
  readonly isBusy?: boolean;
}

export function InboxButton({ label, onPress, isPrimary = false, isBusy = false }: InboxButtonProps) {
  const { colors } = useTheme();
  return (
    <Pressable
      onPress={onPress}
      disabled={isBusy}
      accessibilityRole="button"
      accessibilityState={{ busy: isBusy }}
      style={[styles.button, isPrimary ? { backgroundColor: colors.primary, borderColor: colors.primary } : { backgroundColor: colors.raised, borderColor: colors.border }, isBusy && styles.busy]}
    >
      <Text style={[styles.buttonText, { color: isPrimary ? colors.primaryInk : colors.text }]}>{label}</Text>
    </Pressable>
  );
}

export function Pill({ text, tone = '' }: { readonly text: string; readonly tone?: string }) {
  const { colors } = useTheme();
  const look = tone ? toneColors(colors, tone) : undefined;
  return (
    <View style={[styles.pill, { backgroundColor: look ? look.soft : colors.surfaceMuted, borderColor: look ? look.fg : colors.border }]}>
      <Text style={[styles.pillText, { color: look ? look.fg : colors.textMuted }]}>{text}</Text>
    </View>
  );
}

export function Problem({ text }: { readonly text: string }) {
  const { colors } = useTheme();
  return text ? (
    <Text style={[styles.problem, { color: colors.danger }]} accessibilityRole="alert">
      {text}
    </Text>
  ) : null;
}

export function Loading({ label }: { readonly label: string }) {
  const { colors } = useTheme();
  return <ActivityIndicator color={colors.primary} accessibilityLabel={label} style={styles.loading} />;
}

/** The list's pages: which rows these are, and the way to the ones before and after. */
export function InboxPager({ page, pages, summary, onPage }: { readonly page: number; readonly pages: number; readonly summary: string; readonly onPage: (page: number) => void }) {
  const { colors } = useTheme();
  if (pages <= 1) return null;
  return (
    <View style={styles.pager}>
      <Text style={[styles.text, styles.summary, { color: colors.textMuted }]}>{summary}</Text>
      {page > 1 ? <InboxButton label="Previous" onPress={() => onPage(page - 1)} /> : null}
      {page < pages ? <InboxButton label="Next" onPress={() => onPage(page + 1)} /> : null}
    </View>
  );
}

const styles = StyleSheet.create({
  header: { gap: 4 },
  eyebrow: { fontFamily: fonts.semibold, fontSize: 11, lineHeight: 14, textTransform: 'uppercase', letterSpacing: 0.4 },
  title: { fontFamily: fonts.bold, fontSize: 20, lineHeight: 24 },
  text: { fontFamily: fonts.medium, fontSize: 13, lineHeight: 18 },
  buttons: { flexDirection: 'row', flexWrap: 'wrap', gap: 8, marginTop: 6 },
  back: { flexDirection: 'row', alignItems: 'center', gap: 4, alignSelf: 'flex-start', minHeight: 32 },
  backText: { fontFamily: fonts.semibold, fontSize: 13 },
  button: { minHeight: 40, justifyContent: 'center', alignItems: 'center', borderWidth: 1, borderRadius: radius.sm, paddingHorizontal: 14 },
  busy: { opacity: 0.6 },
  buttonText: { fontFamily: fonts.semibold, fontSize: 13 },
  pill: { borderWidth: 1, borderRadius: 999, paddingHorizontal: 8, paddingVertical: 2 },
  pillText: { fontFamily: fonts.semibold, fontSize: 11 },
  problem: { fontFamily: fonts.medium, fontSize: 13, lineHeight: 18 },
  loading: { padding: 24 },
  pager: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 8 },
  summary: { flexGrow: 1 },
});
