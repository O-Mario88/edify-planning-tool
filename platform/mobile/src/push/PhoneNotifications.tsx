/** Turning this phone's notifications on: offered once over the app, and always in the menu. */
import { useCallback, useEffect, useState } from 'react';
import { AppState, Linking, Pressable, StyleSheet, Text, View } from 'react-native';

import type { EdifyApi } from '../api/edifyApi';
import { fonts, radius, spacing, type, useTheme } from '../theme';
import { PHONE_WORDS, offerIsDue, phoneState, remindLater, turnOff, turnOn } from './phone';
import type { PhoneState } from './phone';

interface Props {
  readonly api: EdifyApi;
  readonly userId: string;
}

function Button({ label, onPress, isMain = false, isBusy = false }: { readonly label: string; readonly onPress: () => void; readonly isMain?: boolean; readonly isBusy?: boolean }) {
  const { colors } = useTheme();
  return (
    <Pressable
      onPress={onPress}
      disabled={isBusy}
      accessibilityRole="button"
      style={[styles.button, { borderColor: isMain ? colors.primary : colors.border, backgroundColor: isMain ? colors.primary : 'transparent' }]}
    >
      <Text style={[styles.buttonText, { color: isMain ? colors.primaryInk : colors.text }]}>{label}</Text>
    </Pressable>
  );
}

/** The menu's card: on or off for this phone. */
export function PhoneNotificationsCard({ api, userId }: Props) {
  const { colors } = useTheme();
  const [state, setState] = useState<PhoneState | null>(null);
  const [trouble, setTrouble] = useState('');
  const [isBusy, setIsBusy] = useState(false);
  const look = useCallback(() => {
    phoneState(api, userId).then(setState, () => setTrouble('Notifications could not be checked just now.'));
  }, [api, userId]);
  useEffect(() => {
    look();
    // Back from the phone's settings.
    const watch = AppState.addEventListener('change', (now) => {
      if (now === 'active') look();
    });
    return () => watch.remove();
  }, [look]);

  async function press() {
    if (state === 'blocked') {
      await Linking.openSettings();
      return;
    }
    setIsBusy(true);
    setTrouble('');
    try {
      if (state === 'on') {
        await turnOff(api);
        setState('off');
      } else {
        setState(await turnOn(api, userId));
      }
    } catch {
      setTrouble('Notifications could not be changed. Check your connection and try again.');
    } finally {
      setIsBusy(false);
    }
  }

  const words = state ? PHONE_WORDS[state] : null;
  return (
    <View style={[styles.card, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
      <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">Phone notifications</Text>
      <Text style={[styles.body, { color: colors.textMuted }]} accessibilityLiveRegion="polite">
        {trouble || words?.line || 'Checking this phone…'}
      </Text>
      {words?.button ? <Button label={words.button} onPress={() => void press()} isMain={state === 'off'} isBusy={isBusy} /> : null}
    </View>
  );
}

/** The first-time offer, over the bottom of the page. */
export function PhoneNotificationsOffer({ api, userId }: Props) {
  const { colors } = useTheme();
  const [isShown, setIsShown] = useState(false);
  const [isBusy, setIsBusy] = useState(false);
  useEffect(() => {
    let isCurrent = true;
    void (async () => {
      const isDue = (await offerIsDue()) && (await phoneState(api, userId)) === 'off';
      if (isCurrent) setIsShown(isDue);
    })().catch(() => undefined); // offline: offered another time
    return () => {
      isCurrent = false;
    };
  }, [api, userId]);
  if (!isShown) return null;

  async function enable() {
    setIsBusy(true);
    await turnOn(api, userId).catch(() => undefined);
    await later();
  }
  async function later() {
    setIsShown(false);
    await remindLater();
  }
  return (
    <View style={[styles.card, styles.offer, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
      <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">Stay updated with Edify</Text>
      <Text style={[styles.body, { color: colors.textMuted }]}>
        Receive activity reminders, approval requests, messages and important updates directly on your phone, even when Edify is closed.
      </Text>
      <View style={styles.buttons}>
        <Button label="Enable Notifications" onPress={() => void enable()} isMain isBusy={isBusy} />
        <Button label="Remind Me Later" onPress={() => void later()} />
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  card: { borderWidth: 1, borderRadius: radius.lg, padding: spacing.lg, gap: spacing.sm },
  offer: { position: 'absolute', left: spacing.md, right: spacing.md, bottom: spacing.md, elevation: 6 },
  title: { fontFamily: fonts.semibold, fontSize: type.body },
  body: { fontFamily: fonts.regular, fontSize: 13, lineHeight: 19 },
  buttons: { flexDirection: 'row', flexWrap: 'wrap', gap: spacing.sm },
  button: { minHeight: 44, borderWidth: 1, borderRadius: radius.pill, paddingHorizontal: spacing.lg, justifyContent: 'center', alignSelf: 'flex-start' },
  buttonText: { fontFamily: fonts.semibold, fontSize: 13 },
});
