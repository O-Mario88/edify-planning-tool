/**
 * The forms a phone keeps for a school (a planned visit's completion, a
 * Project Coordinator's EdTech records), and the ones filled in and waiting. Each opens and saves with no signal.
 */
import { useEffect, useState } from 'react';
import { Pressable, StyleSheet, Text, View } from 'react-native';
import { ChevronRight } from 'lucide-react-native';

import { fonts, radius, spacing, useTheme } from '../theme';
import { WebDrawer } from '../ui/WebDrawer';
import type { DrawerSource } from '../ui/WebDrawer';
import { savedWords } from '../ui/page/savedWords';
import { RECORDER } from './forms';
import { useOffline } from './OfflineContext';
import { FORM_STATUS_TEXT } from './queueLogic';
import type { QueuedForm, SavedForm } from './store';
import { stillToFill } from './stillToFill';

const TIME = new Intl.DateTimeFormat('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit' });

export function KeptForms({ schoolId }: { readonly schoolId: string }) {
  const { colors } = useTheme();
  const { store, account, revision } = useOffline();
  const [forms, setForms] = useState<SavedForm[]>([]);
  const [filled, setFilled] = useState<QueuedForm[]>([]);
  const [open, setOpen] = useState<DrawerSource | null>(null);
  const [said, setSaid] = useState('');
  useEffect(() => {
    if (!store || !account) return;
    let isCurrent = true;
    void Promise.all([store.keptForms(account.userId, schoolId), store.forms(account.userId)]).then(([kept, queued]) => {
      if (!isCurrent) return;
      // An EdTech form can be filled in as often as there is something to record.
      const left = account.role === RECORDER ? { forms: kept, filled: [] } : stillToFill(kept, queued);
      setForms(left.forms);
      setFilled(left.filled);
    });
    return () => {
      isCurrent = false;
    };
  }, [store, account, revision, schoolId]);
  const isRecorder = account?.role === RECORDER;
  if (!isRecorder && forms.length === 0 && filled.length === 0 && !said) return null;
  return (
    <View style={styles.gap}>
      <Text style={[styles.strong, { color: colors.text }]} accessibilityRole="header">
        {isRecorder ? 'Record education technology' : 'Complete a planned visit'}
      </Text>
      {said ? <Text style={[styles.text, { color: colors.success }]} accessibilityRole="alert">{said}</Text> : null}
      {isRecorder && forms.length === 0 ? (
        <Text style={[styles.text, { color: colors.textMuted }]}>
          No forms are kept for this school. Forms are kept for schools you plan to visit in the next two weeks, and for any school whose EdTech page you open while you have signal.
        </Text>
      ) : null}
      {forms.map((form) => (
        <Pressable
          key={form.path}
          onPress={() => {
            setSaid('');
            setOpen({ path: form.path });
          }}
          accessibilityRole="button"
          style={[styles.row, { borderColor: colors.border, backgroundColor: colors.card }]}
        >
          <View style={styles.flex}>
            <Text style={[styles.strong, { color: colors.text }]}>{form.title}</Text>
            <Text style={[styles.meta, { color: colors.textMuted }]}>{form.about}</Text>
          </View>
          <ChevronRight size={20} color={colors.textMuted} />
        </Pressable>
      ))}
      {filled.map((form) => (
        <View key={form.id} style={[styles.row, { borderColor: colors.border, backgroundColor: colors.surfaceMuted }]}>
          <View style={styles.flex}>
            <Text style={[styles.strong, { color: colors.text }]}>{form.title}</Text>
            <Text style={[styles.meta, { color: form.status === 'failed' ? colors.danger : colors.textMuted }]}>{FORM_STATUS_TEXT[form.status]}</Text>
          </View>
        </View>
      ))}
      {open ? (
        <WebDrawer
          source={open}
          onClose={() => setOpen(null)}
          onSaved={(message) => {
            setOpen(null);
            setSaid(message);
          }}
        />
      ) : null}
    </View>
  );
}

/** Every form filled in on this phone and how far it got; one that was refused can be corrected or given up. */
export function FormQueue() {
  const { colors } = useTheme();
  const { store, account, revision, markChanged } = useOffline();
  const [forms, setForms] = useState<QueuedForm[]>([]);
  const [open, setOpen] = useState<QueuedForm | null>(null);
  const [dropping, setDropping] = useState('');
  useEffect(() => {
    if (!store || !account) return;
    let isCurrent = true;
    void store.forms(account.userId).then((list) => {
      if (isCurrent) setForms(list.slice(0, 100));
    });
    return () => {
      isCurrent = false;
    };
  }, [store, account, revision]);
  if (forms.length === 0) return null;

  async function drop(id: string) {
    if (dropping !== id) {
      setDropping(id);
      return;
    }
    setDropping('');
    await store?.dropForm(id);
    markChanged();
  }

  return (
    <View style={styles.gap}>
      <Text style={[styles.strong, { color: colors.text }]}>Forms on this phone</Text>
      {forms.map((form) => (
        <View key={form.id} style={[styles.card, { borderColor: colors.border, backgroundColor: colors.card }]}>
          <Text style={[styles.strong, { color: colors.text }]}>{form.title}</Text>
          <Text style={[styles.text, { color: colors.text }]}>{form.about}</Text>
          <Text style={[styles.text, { color: form.status === 'failed' ? colors.danger : form.status === 'synced' ? colors.success : colors.warning }]}>
            {FORM_STATUS_TEXT[form.status]}
          </Text>
          {form.note ? <Text style={[styles.meta, { color: colors.textMuted }]}>{savedWords(form.note)}</Text> : null}
          <Text style={[styles.meta, { color: colors.textMuted }]}>Filled in {TIME.format(new Date(form.createdAt))}</Text>
          {form.status === 'failed' ? (
            <View style={styles.buttons}>
              <Pressable onPress={() => setOpen(form)} accessibilityRole="button" style={[styles.button, { borderColor: colors.primary }]}>
                <Text style={[styles.buttonText, { color: colors.link }]}>Correct and send</Text>
              </Pressable>
              <Pressable onPress={() => void drop(form.id)} accessibilityRole="button" style={[styles.button, { borderColor: colors.danger }]}>
                <Text style={[styles.buttonText, { color: colors.danger }]}>{dropping === form.id ? 'Press again to delete it' : 'Delete'}</Text>
              </Pressable>
            </View>
          ) : null}
        </View>
      ))}
      {open ? <WebDrawer source={{ form: open }} onClose={() => setOpen(null)} onSaved={() => setOpen(null)} /> : null}
    </View>
  );
}

const styles = StyleSheet.create({
  flex: { flex: 1 },
  gap: { gap: spacing.sm },
  card: { borderWidth: 1, borderRadius: radius.md, padding: spacing.md, gap: 4 },
  row: { flexDirection: 'row', alignItems: 'center', gap: spacing.sm, borderWidth: 1, borderRadius: radius.md, padding: spacing.md, minHeight: 56 },
  strong: { fontFamily: fonts.semibold, fontSize: 15 },
  text: { fontFamily: fonts.medium, fontSize: 14 },
  meta: { fontFamily: fonts.regular, fontSize: 13 },
  buttons: { flexDirection: 'row', flexWrap: 'wrap', gap: spacing.sm, marginTop: spacing.sm },
  button: { borderWidth: 1.5, borderRadius: radius.sm, paddingHorizontal: 14, minHeight: 44, justifyContent: 'center' },
  buttonText: { fontFamily: fonts.semibold, fontSize: 14 },
});
