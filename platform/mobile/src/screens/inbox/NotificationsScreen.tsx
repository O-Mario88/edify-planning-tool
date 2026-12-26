/**
 * The notification centre, as the web has it: what needs an answer, the
 * filters, each notice with what it opens, and how the person is told.
 */
import { useCallback, useEffect, useState } from 'react';
import { Linking, Pressable, RefreshControl, ScrollView, StyleSheet, Switch, Text, View } from 'react-native';

import { describe, useSession } from '../../auth/SessionContext';
import type { GetNotificationCenterResponse, NotificationDelivery, NotificationItem } from '../../gen/edify/screens/v1/notification_center_pb';
import { NotificationCenterService, NotificationStatusAction } from '../../gen/edify/screens/v1/notification_center_pb';
import { fonts, radius, useTheme } from '../../theme';
import type { Choice as SelectChoice } from '../../ui/Select';
import { Select } from '../../ui/Select';
import { noticeTarget } from './inboxData';
import { InboxButton, InboxHeader, InboxPager, Loading, Pill, Problem } from './inboxParts';

const STATUSES: readonly SelectChoice[] = [
  { value: 'all', label: 'All but archived' },
  { value: 'unread', label: 'Unread' },
  { value: 'read', label: 'Read' },
  { value: 'archived', label: 'Archived' },
];
const PRIORITIES: readonly SelectChoice[] = [
  { value: 'low', label: 'Low' },
  { value: 'normal', label: 'Normal' },
  { value: 'high', label: 'High' },
  { value: 'urgent', label: 'Critical / Urgent' },
];
const PRIORITY_TONES: Readonly<Record<string, string>> = { urgent: 'danger', high: 'warning' };

/** Each category once: the list can name one again for each time it was raised. */
function categories(answer: GetNotificationCenterResponse): SelectChoice[] {
  return [...new Map((answer.filters?.categories ?? []).map((option) => [option.value, { value: option.value, label: option.label }])).values()];
}

export function NotificationsScreen({ onOpen }: { readonly onOpen: (url: string) => void }) {
  const { api, environment } = useSession();
  const { colors } = useTheme();
  const [query, setQuery] = useState({ status: 'all', priority: '', category: '', actionRequired: false, page: '' });
  const [answer, setAnswer] = useState<GetNotificationCenterResponse | null>(null);
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  const load = useCallback(async () => {
    setIsBusy(true);
    setError('');
    try {
      setAnswer(await api.call(NotificationCenterService.method.getNotificationCenter, query));
    } catch (cause) {
      setError(describe(cause));
    } finally {
      setIsBusy(false);
    }
  }, [api, query]);
  useEffect(() => {
    void load();
  }, [load]);

  async function mark(action: NotificationStatusAction, notificationId = '') {
    if (isBusy) return;
    setIsBusy(true);
    setError('');
    try {
      await api.call(NotificationCenterService.method.updateNotificationStatus, { action, notificationId });
    } catch (cause) {
      setIsBusy(false);
      setError(describe(cause));
      return;
    }
    await load();
  }

  function open(item: NotificationItem) {
    const target = noticeTarget(item.targetRoute);
    if (!target) {
      void Linking.openURL(item.targetRoute);
      return;
    }
    onOpen(target);
  }

  const set = (change: Partial<typeof query>) => setQuery((now) => ({ ...now, page: '', ...change }));
  const page = answer?.page;
  const total = Number(page?.total ?? 0);
  const first = page ? (page.page - 1) * page.pageSize + 1 : 0;
  return (
    <ScrollView
      contentContainerStyle={styles.page}
      refreshControl={<RefreshControl refreshing={isBusy && answer !== null} onRefresh={() => void load()} />}
    >
      <InboxHeader eyebrow="Communication" title="Notifications" description="Edify Alert Operations · Keep Track of Actionable Tasks">
        <InboxButton label="Mark All Read" isBusy={isBusy} onPress={() => void mark(NotificationStatusAction.READ_ALL)} />
        <InboxButton label="Archive All Read" isBusy={isBusy} onPress={() => void mark(NotificationStatusAction.ARCHIVE_READ)} />
      </InboxHeader>
      <Problem text={error} />
      {!answer && !error ? <Loading label="Loading notifications" /> : null}
      {answer ? (
        <>
          <View style={styles.row}>
            <Figure label="Action required" value={answer.kpis?.actionRequired ?? 0} color={colors.warning} />
            <Figure label="Critical tasks" value={answer.kpis?.critical ?? 0} color={colors.danger} />
          </View>
          <View style={styles.row}>
            <View style={styles.filter}>
              <Select variant="filter" label="Status" placeholder="Status" hasEmptyChoice={false} value={query.status} choices={STATUSES} onChange={(status) => set({ status })} />
            </View>
            <View style={styles.filter}>
              <Select variant="filter" label="Priority" placeholder="All Priorities" value={query.priority} choices={PRIORITIES} onChange={(priority) => set({ priority })} />
            </View>
            <View style={styles.filter}>
              <Select variant="filter" label="Category" placeholder="All Categories" value={query.category} choices={categories(answer)} onChange={(category) => set({ category })} />
            </View>
          </View>
          <Choice label="Action Required Only" isOn={query.actionRequired} onChange={(actionRequired) => set({ actionRequired })} />
          <View style={[styles.card, { backgroundColor: colors.raised, borderColor: colors.raisedBorder, opacity: isBusy ? 0.6 : 1 }]}>
            {answer.notifications.map((item, index) => (
              <Notice key={item.id} item={item} isFirst={index === 0} onOpen={() => open(item)} onMark={(action) => void mark(action, item.id)} />
            ))}
            {answer.notifications.length === 0 ? (
              <View style={styles.notice}>
                <Text style={[styles.title, { color: colors.text }]}>All caught up!</Text>
                <Text style={[styles.text, { color: colors.textMuted }]}>No notifications match these filters. New ones appear here as they are raised.</Text>
              </View>
            ) : null}
          </View>
          {page ? (
            <InboxPager
              page={page.page}
              pages={page.totalPages}
              summary={`Showing ${first}–${Math.min(page.page * page.pageSize, total)} of ${total}`}
              onPage={(next) => setQuery((now) => ({ ...now, page: String(next) }))}
            />
          ) : null}
          {answer.delivery ? <Delivery delivery={answer.delivery} webUrl={environment.identityUrl} /> : null}
        </>
      ) : null}
    </ScrollView>
  );
}

function Figure({ label, value, color }: { readonly label: string; readonly value: number; readonly color: string }) {
  const { colors } = useTheme();
  return (
    <View style={[styles.card, styles.figure, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
      <Text style={[styles.text, { color: colors.textMuted }]}>{label}</Text>
      <Text style={[styles.value, { color }]}>{value}</Text>
    </View>
  );
}

function Notice({ item, isFirst, onOpen, onMark }: { readonly item: NotificationItem; readonly isFirst: boolean; readonly onOpen: () => void; readonly onMark: (action: NotificationStatusAction) => void }) {
  const { colors } = useTheme();
  return (
    <View style={[styles.notice, !isFirst && { borderTopWidth: 1, borderTopColor: colors.raisedBorder }, item.unread && { backgroundColor: colors.primarySoft }]}>
      <Text style={[styles.title, { color: colors.text }]}>{item.title}</Text>
      <View style={styles.wrap}>
        <Pill text={item.categoryLabel} />
        <Pill text={item.priorityLabel} tone={PRIORITY_TONES[item.priority] ?? ''} />
        {item.actionRequired ? <Pill text="Action Required" tone="danger" /> : null}
      </View>
      {item.body ? <Text style={[styles.text, { color: colors.textMuted }]}>{item.body}</Text> : null}
      <Text style={[styles.small, { color: colors.textSubtle }]}>{[item.createdLabel, item.senderName && `From ${item.senderName}`].filter(Boolean).join(' · ')}</Text>
      <View style={styles.wrap}>
        {item.targetRoute ? <InboxButton label={item.actionLabel || 'Open'} isPrimary onPress={onOpen} /> : null}
        {item.canMarkRead ? <InboxButton label="Mark read" onPress={() => onMark(NotificationStatusAction.READ)} /> : null}
        {item.canArchive ? <InboxButton label="Archive" onPress={() => onMark(NotificationStatusAction.ARCHIVE)} /> : null}
      </View>
    </View>
  );
}

/** "How you are told": push to every device, email, and what not to email. */
function Delivery({ delivery, webUrl }: { readonly delivery: NotificationDelivery; readonly webUrl: string }) {
  const { api } = useSession();
  const { colors } = useTheme();
  const [isPush, setIsPush] = useState(delivery.pushEnabled);
  const [isEmail, setIsEmail] = useState(delivery.emailEnabled);
  const [muted, setMuted] = useState<readonly string[]>(delivery.categories.filter((category) => category.muted).map((category) => category.value));
  const [said, setSaid] = useState('');
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  async function save() {
    setIsBusy(true);
    setSaid('');
    setError('');
    try {
      await api.json('/api/v1/notifications/preferences', { emailEnabled: isEmail, pushEnabled: isPush, mutedCategories: muted });
      setSaid('Saved.');
    } catch (cause) {
      setError(describe(cause));
    } finally {
      setIsBusy(false);
    }
  }

  return (
    <View style={[styles.card, styles.notice, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
      <Text style={[styles.title, { color: colors.text }]}>How you are told</Text>
      <Text style={[styles.text, { color: colors.textMuted }]}>Everything is always here in Edify. Choose where else it reaches you.</Text>
      <Choice label="Send push notifications" isOn={isPush} onChange={setIsPush} />
      {!delivery.emailConfigured ? (
        <Text style={[styles.text, { color: colors.warning }]}>Email is not set up on this server yet, so nothing is emailed for now. Your choice is kept for when it is.</Text>
      ) : null}
      <Choice label={`Email ${delivery.address}`} isOn={isEmail} onChange={setIsEmail} />
      {delivery.categories.length > 0 ? <Text style={[styles.text, { color: colors.textMuted }]}>Don&apos;t email me about:</Text> : null}
      {delivery.categories.map((category) => (
        <Choice
          key={category.value}
          label={category.label}
          isOn={muted.includes(category.value)}
          onChange={(isOn) => setMuted((now) => (isOn ? [...now, category.value] : now.filter((value) => value !== category.value)))}
        />
      ))}
      <Problem text={error} />
      <View style={styles.wrap}>
        <InboxButton label={isBusy ? 'Saving…' : 'Save preferences'} isPrimary isBusy={isBusy} onPress={() => void save()} />
        {said ? <Text style={[styles.text, { color: colors.success }]} accessibilityRole="alert">{said}</Text> : null}
      </View>
      <Pressable onPress={() => void Linking.openURL(`${webUrl}/settings`)} accessibilityRole="link" style={styles.link}>
        <Text style={[styles.title, { color: colors.link }]}>Two-step verification and other settings, on the web</Text>
      </Pressable>
    </View>
  );
}

function Choice({ label, isOn, onChange }: { readonly label: string; readonly isOn: boolean; readonly onChange: (isOn: boolean) => void }) {
  const { colors } = useTheme();
  return (
    <View style={styles.choice}>
      <Text style={[styles.text, styles.grow, { color: colors.text }]}>{label}</Text>
      <Switch style={styles.toggle} value={isOn} onValueChange={onChange} accessibilityLabel={label} trackColor={{ true: colors.primary, false: colors.borderStrong }} />
    </View>
  );
}

const styles = StyleSheet.create({
  page: { paddingHorizontal: 16, paddingTop: 14, paddingBottom: 32, gap: 10 },
  row: { flexDirection: 'row', gap: 8 },
  wrap: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 8 },
  grow: { flex: 1 },
  filter: { flex: 1, minWidth: 0 },
  card: { borderWidth: 1, borderRadius: radius.lg, overflow: 'hidden' },
  figure: { flex: 1, padding: 12, gap: 2 },
  value: { fontFamily: fonts.bold, fontSize: 20 },
  notice: { padding: 14, gap: 6 },
  title: { fontFamily: fonts.bold, fontSize: 14, lineHeight: 19 },
  text: { fontFamily: fonts.medium, fontSize: 13, lineHeight: 18 },
  small: { fontFamily: fonts.medium, fontSize: 12, lineHeight: 16 },
  choice: { flexDirection: 'row', alignItems: 'center', gap: 12, minHeight: 44 },
  // React Native sets an iPhone's switch at the top of its row.
  toggle: { alignSelf: 'center' },
  link: { minHeight: 44, justifyContent: 'center' },
});
