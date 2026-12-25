/**
 * A Document Library document on a phone (the web's reader): the reading time
 * its reader has and still owes, and the document itself, which opens on the
 * web. Reading time is counted there; the app never claims any.
 */
import { Pressable, StyleSheet, Text, View } from 'react-native';

import type { PageReader } from '../../gen/edify/screens/v1/page_pb';
import { fonts, useTheme } from '../../theme';
import { cardStyles, usePageLink } from './shared';

/** "2m 5s". */
export function durationLabel(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds));
  const minutes = Math.floor(total / 60);
  return minutes ? `${minutes}m ${total % 60}s` : `${total % 60}s`;
}

export function PageReaderView({ reader }: { readonly reader: PageReader }) {
  const { colors } = useTheme();
  const openLink = usePageLink();
  const isRead = reader.requiredSeconds > 0 && reader.activeSeconds >= reader.requiredSeconds;
  if (reader.inline && !reader.required) {
    return null;
  }
  return (
    <View style={[cardStyles.card, cardStyles.padded, styles.stack, { backgroundColor: colors.raised, borderColor: colors.border }]}>
      {reader.required ? (
        <>
          {reader.inline ? null : (
            <Text style={[styles.lead, { color: colors.text }]}>This document requires your response. {reader.reason}</Text>
          )}
          <Text style={[styles.line, { color: colors.textMuted }]}>
            Active reading time {durationLabel(reader.activeSeconds)} of {durationLabel(reader.requiredSeconds)} required
            {isRead ? ' · Completed reading' : ''}. Reading time is counted on the web.
          </Text>
        </>
      ) : null}
      {reader.inline ? null : (
        <>
          {reader.unavailable ? <Text style={[styles.line, { color: colors.textMuted }]}>{reader.unavailable}</Text> : null}
          {reader.previewHref ? (
            <Pressable accessibilityRole="link" onPress={() => openLink(reader.previewHref)} hitSlop={8}>
              <Text style={[styles.lead, { color: colors.primary }]}>Read the document</Text>
            </Pressable>
          ) : null}
          {reader.downloadHref ? (
            <Pressable accessibilityRole="link" onPress={() => openLink(reader.downloadHref)} hitSlop={8}>
              <Text style={[styles.lead, { color: colors.primary }]}>Download</Text>
            </Pressable>
          ) : null}
        </>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  stack: { gap: 10 },
  lead: { fontFamily: fonts.semibold, fontSize: 14, lineHeight: 20 },
  line: { fontFamily: fonts.regular, fontSize: 13, lineHeight: 19 },
});
