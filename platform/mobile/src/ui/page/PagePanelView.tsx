/**
 * A titled card of record details (a profile's Details tab, SSA history):
 * its title, the line under it and its badges, then its parts in the page's
 * order — sub-headings, paragraphs, fields ("Label: value", one to a line), data rows, linked lists and a meter.
 */
import { useContext } from 'react';
import { Pressable, StyleSheet, Text, View } from 'react-native';
import { ChevronLeft, ChevronRight } from 'lucide-react-native';

import type { PageFact, PageLink, PagePanel, PagePanelItem } from '../../gen/edify/screens/v1/page_pb';
import { fonts, useTheme } from '../../theme';
import { FigureLine } from './FigureLine';
import { isFigure } from './figureFacts';
import { isStepper, stepOf } from './presentBlocks';
import { InFormContext, cardStyles, toneColor, usePageLink } from './shared';

/** Links that step through periods ("‹ Previous week" … "Next week ›") as one
 *  segmented control the card's width, as on the web (PeriodStepper). From
 *  last week "This week" leads where "Next week" does, so it is dropped. */
function Stepper({ links }: { readonly links: readonly PageLink[] }) {
  const { colors } = useTheme();
  const openLink = usePageLink();
  const all = links.map((link) => ({ link, ...stepOf(link) }));
  const steps = all.filter((step) => step.way !== 'here' || !all.some((other) => other !== step && other.link.href === step.link.href));
  return (
    <View style={[styles.stepper, { borderColor: colors.raisedBorder, backgroundColor: colors.raised }]} accessibilityLabel="Choose the period">
      {steps.map(({ link, words, way }, index) => (
        <Pressable
          key={`${index}-${words}`}
          onPress={() => openLink(link.href)}
          accessibilityRole="link"
          style={[styles.step, index > 0 && { borderLeftWidth: 1, borderLeftColor: colors.raisedBorder }]}
        >
          {way === 'back' ? <ChevronLeft size={16} color={colors.text} /> : null}
          <Text style={[styles.stepText, { color: colors.text }]} numberOfLines={1}>
            {words}
          </Text>
          {way === 'forward' ? <ChevronRight size={16} color={colors.text} /> : null}
        </Pressable>
      ))}
    </View>
  );
}

export function PagePanelView({ panel }: { readonly panel: PagePanel }) {
  const { colors } = useTheme();
  const isInForm = useContext(InFormContext);
  const hasHead = panel.title !== '' || panel.badges.length > 0;
  // A form's own buttons (Return, Schedule) stand on the form, not on a card of their own.
  if (isInForm && !hasHead && panel.items.every((item) => item.kind.case === 'links')) {
    return panel.items.map((item, index) => <Item key={index} item={item} />);
  }
  return (
    <View style={[cardStyles.card, styles.clip, { backgroundColor: colors.raised, borderColor: colors.border }]}>
      {hasHead ? (
        <View style={[styles.head, { borderBottomColor: colors.raisedBorder }]}>
          <View style={styles.titleLine}>
            <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
              {panel.title}
            </Text>
            {panel.badges.map((badge) => (
              <View key={badge.text} style={[styles.badge, { backgroundColor: colors.primarySoft, borderColor: colors.outlineBorder }]}>
                <Text style={[styles.badgeText, { color: colors.link }]}>{badge.text}</Text>
              </View>
            ))}
          </View>
          {panel.subtitle ? <Text style={[styles.subtitle, { color: colors.textMuted }]}>{panel.subtitle}</Text> : null}
        </View>
      ) : null}
      <View style={styles.body}>
        {panel.items.map((item, index) => (
          <Item key={index} item={item} />
        ))}
      </View>
    </View>
  );
}

function Item({ item }: { readonly item: PagePanelItem }) {
  const { colors } = useTheme();
  const isInForm = useContext(InFormContext);
  const openLink = usePageLink();
  const kind = item.kind;
  switch (kind.case) {
    case 'heading':
      return (
        <Text style={[styles.heading, { color: colors.text }]} accessibilityRole="header">
          {kind.value}
        </Text>
      );
    case 'text':
      return (
        <FigureLine text={kind.value} style={[styles.text, { color: toneColor(colors, item.tone) ?? colors.textMuted }]} />
      );
    case 'fields':
      return (
        <View>
          {kind.value.facts.map((field, index) => (
            <Field key={`${field.label}-${index}`} field={field} isFirst={index === 0} />
          ))}
        </View>
      );
    case 'rows':
      return (
        <View>
          {kind.value.rows.map((row, index) => (
            <View
              key={index}
              style={[styles.dataRow, { borderBottomColor: colors.raisedBorder }]}
            >
              <View style={styles.dataLine}>
                <Text style={[styles.dataLabel, { color: colors.text }]}>{row.label}</Text>
                <Text style={[styles.dataValue, { color: toneColor(colors, row.tone) ?? colors.text }]}>{row.value}</Text>
              </View>
              {row.meta ? <Text style={[styles.dataMeta, { color: colors.textMuted }]}>{row.meta}</Text> : null}
            </View>
          ))}
        </View>
      );
    case 'links':
      if (isStepper(kind.value.links)) return <Stepper links={kind.value.links} />;
      if (kind.value.links.length > 1 && kind.value.links.every((link) => link.caption && link.href && !link.drawer)) {
        // Pages or records, each with a line about it: rows that open, as on the web.
        return (
          <View>
            {kind.value.links.map((link, index) => (
              <Pressable
                key={`${link.text}-${link.caption}`}
                onPress={() => openLink(link.href, link.drawer)}
                accessibilityRole="link"
                style={[styles.linkRow, index > 0 && { borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border }]}
              >
                <View style={styles.linkRowText}>
                  <Text style={[styles.linkText, { color: colors.text }]}>{link.text}</Text>
                  {isFigure(link.caption) ? null : <Text style={[styles.caption, { color: colors.textMuted }]}>{link.caption}</Text>}
                </View>
                {isFigure(link.caption) ? <Text style={[styles.dataValue, { color: colors.text }]}>{link.caption}</Text> : null}
                <ChevronRight size={18} color={colors.textMuted} />
              </Pressable>
            ))}
          </View>
        );
      }
      return (
        <View style={styles.links}>
          {kind.value.links.map((link) => (
            <Pressable
              key={`${link.text}-${link.caption}`}
              onPress={link.href ? () => openLink(link.href, link.drawer) : undefined}
              disabled={!link.href}
              accessibilityRole={link.href ? 'link' : 'text'}
              style={isInForm && link.href && link.drawer ? [styles.formButton, { borderColor: colors.outlineBorder, backgroundColor: colors.raised }] : null}
            >
              <Text style={[styles.linkText, { color: colors.text }]}>{link.text}</Text>
              {link.caption ? <Text style={[styles.caption, { color: colors.textMuted }]}>{link.caption}</Text> : null}
            </Pressable>
          ))}
        </View>
      );
    case 'meter':
      return (
        <View style={styles.meter}>
          <Text style={[styles.figure, { color: colors.text }]}>
            {kind.value.value} <Text style={[styles.caption, { color: colors.textMuted }]}>{kind.value.label}</Text>
          </Text>
          <View style={[styles.track, { backgroundColor: colors.border }]}>
            <View style={[styles.fill, { width: `${Math.min(100, kind.value.fraction * 100)}%`, backgroundColor: colors.primary }]} />
          </View>
        </View>
      );
    default:
      return null;
  }
}

function Field({ field, isFirst }: { readonly field: PageFact; readonly isFirst: boolean }) {
  const { colors } = useTheme();
  const openLink = usePageLink();
  return (
    <View style={[styles.field, !isFirst && { borderTopWidth: 1, borderTopColor: colors.raisedBorder }]}>
      {/* Owner 2026-11-12: "Cluster: Not in a cluster" on one line, the value in blue. */}
      <Text style={[styles.fieldLabel, { color: colors.text }]}>
        {field.label}:{' '}
        <Text
          onPress={field.href ? () => openLink(field.href) : undefined}
          accessibilityRole={field.href ? 'link' : 'text'}
          style={[styles.fieldValue, { color: colors.link }]}
        >
          {field.value}
        </Text>
      </Text>
    </View>
  );
}

const styles = StyleSheet.create({
  clip: { overflow: 'hidden' },
  head: { padding: 16, paddingBottom: 12, borderBottomWidth: 1, gap: 4 },
  titleLine: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 8, justifyContent: 'space-between' },
  title: { flexShrink: 1, fontFamily: fonts.bold, fontSize: 15 },
  subtitle: { fontFamily: fonts.semibold, fontSize: 13, lineHeight: 16 },
  badge: { borderWidth: 1, borderRadius: 999, paddingHorizontal: 8, paddingVertical: 2 },
  badgeText: { fontFamily: fonts.semibold, fontSize: 12 },
  body: { padding: 16, gap: 8 },
  heading: { fontFamily: fonts.bold, fontSize: 15, marginTop: 4 },
  text: { fontFamily: fonts.medium, fontSize: 13, lineHeight: 19 },
  field: { paddingVertical: 9.6 },
  fieldLabel: { fontFamily: fonts.semibold, fontSize: 13 },
  fieldValue: { fontFamily: fonts.bold, fontSize: 13 },
  dataRow: { paddingVertical: 12, borderBottomWidth: 1, gap: 4 },
  // The label takes the line and its figure is ruled to the right edge, so a
  // column of figures lines up down the card.
  dataLine: { flexDirection: 'row', alignItems: 'baseline', justifyContent: 'space-between', gap: 12 },
  dataLabel: { flex: 1, fontFamily: fonts.semibold, fontSize: 13 },
  dataValue: { fontFamily: fonts.bold, fontSize: 13, fontVariant: ['tabular-nums'], textAlign: 'right' },
  dataMeta: { fontFamily: fonts.semibold, fontSize: 13 },
  links: { gap: 8 },
  linkRow: { flexDirection: 'row', alignItems: 'center', gap: 12, minHeight: 44, paddingVertical: 10 },
  linkRowText: { flex: 1, gap: 2 },
  formButton: { minHeight: 44, justifyContent: 'center', borderWidth: 1, borderRadius: 10, paddingHorizontal: 14, paddingVertical: 8 },
  stepper: { flexDirection: 'row', borderWidth: 1, borderRadius: 10, overflow: 'hidden' },
  step: { flex: 1, height: 36, flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 4, paddingHorizontal: 8 },
  stepText: { fontFamily: fonts.semibold, fontSize: 13 },
  linkText: { fontFamily: fonts.semibold, fontSize: 15 },
  caption: { fontFamily: fonts.semibold, fontSize: 12 },
  meter: { gap: 8 },
  figure: { fontFamily: fonts.medium, fontSize: 20 },
  track: { height: 6, borderRadius: 999, overflow: 'hidden' },
  fill: { height: 6 },
});
