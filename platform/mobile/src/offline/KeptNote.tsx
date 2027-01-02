/** Says that a page is the phone's own copy, and how old it is, until the server's answer takes its place. */
import { StyleSheet, Text } from 'react-native';

import { fonts, useTheme } from '../theme';
import { asOf } from './keptAnswers';

export function KeptNote({ at, isFailed }: { readonly at: number; readonly isFailed: boolean }) {
  const { colors } = useTheme();
  if (at === 0) return null;
  return (
    <Text style={[styles.note, { color: colors.textSubtle }]} accessibilityLiveRegion="polite">
      {isFailed ? `Could not update. This is from ${asOf(at)}.` : `From ${asOf(at)}. Checking for changes…`}
    </Text>
  );
}

const styles = StyleSheet.create({ note: { fontFamily: fonts.medium, fontSize: 12 } });
