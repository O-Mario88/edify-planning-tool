/**
 * Messages: the inbox, a conversation and a new message, as the web's
 * Messages page has them, one at a time on a phone. Files and forwarding use
 * the web's own forms (WebDrawer); a reply is written under the conversation.
 */
import { useCallback, useEffect, useState } from 'react';
import { Linking, Pressable, RefreshControl, ScrollView, StyleSheet, Text, View } from 'react-native';

import { describe, useSession } from '../../auth/SessionContext';
import type { ListThreadsResponse, ThreadRow } from '../../gen/edify/messaging/v1/messaging_pb';
import { MessagingService } from '../../gen/edify/messaging/v1/messaging_pb';
import { fonts, radius, useTheme } from '../../theme';
import { DrawerInput } from '../../ui/drawerParts';
import { TabRail } from '../../ui/page/PageHeaderParts';
import { Select } from '../../ui/Select';
import { WebDrawer } from '../../ui/WebDrawer';
import type { ComposeChoices, InboxView, ThreadDetail } from './inboxData';
import { MESSAGES_URL, inboxView, whenWritten, writePath } from './inboxData';
import { BackLink, InboxButton, InboxHeader, InboxPager, Loading, Pill, Problem } from './inboxParts';

/** A record's or a priority's pill, by the gateway's name for its colour. */
const PILL_TONES: Readonly<Record<string, string>> = { finance: 'warning', leave: 'success', alert: 'danger', plain: '' };
const pillTone = (tone: string) => PILL_TONES[tone] ?? 'info';

export function MessagesScreen({ url }: { readonly url: string }) {
  const [view, setView] = useState<InboxView>(() => inboxView(url));
  /** The form open over the screen (a new message, a forward, a reply with files). */
  const [drawer, setDrawer] = useState('');
  const [said, setSaid] = useState('');
  /** Counts the saves, so what is on screen is read again after one. */
  const [reads, setReads] = useState(0);
  const back = useCallback(() => setView({ kind: 'list' }), []);

  return (
    <>
      {view.kind === 'list' ? (
        <Inbox key={reads} said={said} onOpen={(id) => setView({ kind: 'thread', id })} onCompose={() => setView({ kind: 'compose' })} />
      ) : view.kind === 'compose' ? (
        <Compose key={reads} said={said} onBack={back} onWrite={setDrawer} />
      ) : (
        <Conversation key={reads} view={view} said={said} onBack={back} onForm={setDrawer} />
      )}
      {drawer ? (
        <WebDrawer
          source={{ path: drawer }}
          onClose={() => setDrawer('')}
          onSaved={(message, redirect) => {
            setDrawer('');
            setSaid(message);
            if (redirect.startsWith(MESSAGES_URL)) setView(inboxView(redirect));
            setReads((count) => count + 1);
          }}
        />
      ) : null}
    </>
  );
}

function Said({ text }: { readonly text: string }) {
  const { colors } = useTheme();
  return text ? (
    <Text style={[styles.text, { color: colors.success }]} accessibilityRole="alert" accessibilityLiveRegion="polite">
      {text}
    </Text>
  ) : null;
}

function Inbox({ said, onOpen, onCompose }: { readonly said: string; readonly onOpen: (id: string) => void; readonly onCompose: () => void }) {
  const { api } = useSession();
  const { colors } = useTheme();
  const [query, setQuery] = useState({ tab: '', q: '', sort: '', page: '' });
  const [search, setSearch] = useState('');
  const [answer, setAnswer] = useState<ListThreadsResponse | null>(null);
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  const load = useCallback(async () => {
    setIsBusy(true);
    setError('');
    try {
      setAnswer(await api.call(MessagingService.method.listThreads, query));
    } catch (cause) {
      setError(describe(cause));
    } finally {
      setIsBusy(false);
    }
  }, [api, query]);
  useEffect(() => {
    void load();
  }, [load]);

  const pager = answer?.pager;
  return (
    <ScrollView
      contentContainerStyle={styles.page}
      keyboardShouldPersistTaps="handled"
      refreshControl={<RefreshControl refreshing={isBusy && answer !== null} onRefresh={() => void load()} />}
    >
      <InboxHeader eyebrow={answer?.eyebrow ?? ''} title={answer?.title || 'Messages'} description={answer?.description ?? ''}>
        <InboxButton label="New Message" isPrimary onPress={onCompose} />
      </InboxHeader>
      <Said text={said} />
      <DrawerInput
        value={search}
        onChangeText={setSearch}
        onSubmitEditing={() => setQuery((now) => ({ ...now, q: search.trim(), page: '' }))}
        returnKeyType="search"
        placeholder={answer?.searchPlaceholder || 'Search messages'}
        accessibilityLabel="Search messages"
      />
      {answer ? (
        <>
          <TabRail
            tabs={answer.tabs.map((tab) => ({ key: tab.key, label: tab.hasCount && tab.count > 0 ? `${tab.label} ${tab.count}` : tab.label, active: tab.active }))}
            onPick={(tab) => setQuery((now) => ({ ...now, tab: tab === 'all' ? '' : tab, page: '' }))}
          />
          <Select
            variant="filter"
            label="Sort conversations"
            placeholder="Newest"
            hasEmptyChoice={false}
            value={answer.sorts.find((sort) => sort.selected)?.value ?? answer.sort}
            choices={answer.sorts}
            onChange={(sort) => setQuery((now) => ({ ...now, sort, page: '' }))}
          />
        </>
      ) : null}
      <Problem text={error} />
      {!answer && !error ? <Loading label="Loading messages" /> : null}
      {answer ? (
        <View style={[styles.card, { backgroundColor: colors.raised, borderColor: colors.raisedBorder, opacity: isBusy ? 0.6 : 1 }]}>
          {answer.threads.map((row, index) => (
            <Thread key={row.id} row={row} isFirst={index === 0} onPress={() => onOpen(row.id)} />
          ))}
          {answer.threads.length === 0 ? (
            <View style={styles.empty}>
              <Text style={[styles.name, { color: colors.text }]}>{answer.emptyTitle}</Text>
              <Text style={[styles.text, { color: colors.textMuted }]}>{answer.emptyMessage}</Text>
            </View>
          ) : null}
        </View>
      ) : null}
      {pager?.shown ? <InboxPager page={pager.page} pages={pager.pages} summary={pager.summary} onPage={(page) => setQuery((now) => ({ ...now, page: String(page) }))} /> : null}
      {answer && answer.messageRules.length > 0 ? (
        <View style={[styles.card, styles.padded, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
          <Text style={[styles.name, { color: colors.text }]}>Message Rules</Text>
          {answer.messageRules.map((rule) => (
            <Text key={rule} style={[styles.text, { color: colors.textMuted }]}>
              ✓ {rule}
            </Text>
          ))}
        </View>
      ) : null}
    </ScrollView>
  );
}

function Thread({ row, isFirst, onPress }: { readonly row: ThreadRow; readonly isFirst: boolean; readonly onPress: () => void }) {
  const { colors } = useTheme();
  return (
    <Pressable
      onPress={onPress}
      accessibilityRole="link"
      accessibilityLabel={`${row.unread ? 'Unread. ' : ''}${row.senderName}: ${row.subject}. ${row.lastAtLabel}`}
      style={[styles.thread, !isFirst && { borderTopWidth: 1, borderTopColor: colors.raisedBorder }, row.unread && { backgroundColor: colors.primarySoft }]}
    >
      <View style={styles.line}>
        <Text style={[styles.name, styles.grow, { color: colors.text }]}>{row.senderName}</Text>
        <Text style={[styles.small, { color: colors.textMuted }]}>{row.lastAtLabel}</Text>
      </View>
      <Text style={[row.unread ? styles.name : styles.text, { color: colors.text }]}>{row.subject}</Text>
      <Text style={[styles.text, { color: colors.textMuted }]} numberOfLines={2}>
        {row.snippet}
      </Text>
      <View style={styles.pills}>
        {row.unread ? <Pill text="Unread" tone="info" /> : null}
        {row.contextBadge ? <Pill text={row.contextBadge} tone={pillTone(row.contextTone)} /> : null}
        {row.priorityBadge ? <Pill text={row.priorityBadge} tone={pillTone(row.priorityTone)} /> : null}
        {row.starred ? <Pill text="★ Starred" /> : null}
      </View>
    </Pressable>
  );
}

interface ConversationProps {
  readonly view: Extract<InboxView, { kind: 'thread' | 'message' }>;
  readonly said: string;
  readonly onBack: () => void;
  readonly onForm: (path: string) => void;
}

function Conversation({ view, said, onBack, onForm }: ConversationProps) {
  const { api, environment } = useSession();
  const { colors } = useTheme();
  const [detail, setDetail] = useState<ThreadDetail | null>(null);
  const [reply, setReply] = useState('');
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  const load = useCallback(async () => {
    setError('');
    try {
      const id = view.kind === 'thread' ? view.id : (await api.json<{ threadId: string }>(`/api/v1/message-threads/${encodeURIComponent(view.id)}`)).threadId;
      setDetail(await api.json<ThreadDetail>(`/api/v1/messages/threads/${encodeURIComponent(id)}`));
    } catch (cause) {
      setError(describe(cause));
    }
  }, [api, view]);
  useEffect(() => {
    void load();
  }, [load]);

  async function run(work: () => Promise<void>) {
    if (isBusy) return;
    setIsBusy(true);
    setError('');
    try {
      await work();
    } catch (cause) {
      setError(describe(cause));
    } finally {
      setIsBusy(false);
    }
  }

  if (!detail) {
    return (
      <ScrollView contentContainerStyle={styles.page}>
        <BackLink label="All messages" onPress={onBack} />
        {error ? <Problem text={error} /> : <Loading label="Loading the conversation" />}
      </ScrollView>
    );
  }
  const thread = encodeURIComponent(detail.id);
  const setState = (action: string) =>
    run(async () => {
      await api.json(`/api/v1/messages/threads/${thread}/state`, { action });
      if (action === 'archive') onBack();
      else await load();
    });
  const send = () =>
    run(async () => {
      const body = reply.trim();
      if (!body) {
        setError('Write your reply first.');
        return;
      }
      const answer = await api.saveDrawer(`/messages/thread/${thread}/reply`, { body });
      if (!answer.saved) {
        setError(answer.error || 'The reply was not sent. Try again.');
        return;
      }
      setReply('');
      await load();
    });

  return (
    <ScrollView contentContainerStyle={styles.page} keyboardShouldPersistTaps="handled">
      <BackLink label="All messages" onPress={onBack} />
      <Text style={[styles.subject, { color: colors.text }]} accessibilityRole="header">
        {detail.subject}
      </Text>
      <Text style={[styles.text, { color: colors.textMuted }]}>Participants: {detail.participants.join(', ')}</Text>
      {detail.contextLabel ? <Text style={[styles.text, { color: colors.textMuted }]}>About: {detail.contextLabel}</Text> : null}
      <View style={styles.pills}>
        <InboxButton label="Forward" onPress={() => onForm(writePath({ forward: detail.id }))} />
        <InboxButton label={detail.starred ? '★ Starred' : '☆ Star'} isBusy={isBusy} onPress={() => void setState(detail.starred ? 'unstar' : 'star')} />
        <InboxButton label={detail.archived ? 'Unarchive' : 'Archive'} isBusy={isBusy} onPress={() => void setState(detail.archived ? 'unarchive' : 'archive')} />
      </View>
      <Said text={said} />
      {detail.messages.map((message) => (
        <View key={message.id} style={[styles.card, styles.padded, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
          <View style={styles.line}>
            <Text style={[styles.name, styles.grow, { color: colors.text }]}>{message.senderName}</Text>
            <Text style={[styles.small, { color: colors.textMuted }]}>{whenWritten(message.createdAt)}</Text>
          </View>
          <Text style={[styles.body, { color: colors.text }]} selectable>
            {message.body}
          </Text>
          {message.attachments?.map((file) => (
            <InboxButton key={file.id} label={file.name} onPress={() => void Linking.openURL(`${environment.identityUrl}${file.href}`)} />
          ))}
        </View>
      ))}
      {detail.canReply ? (
        <View style={styles.reply}>
          <Text style={[styles.name, { color: colors.text }]}>Reply</Text>
          <DrawerInput value={reply} onChangeText={setReply} multiline placeholder="Write your reply…" accessibilityLabel="Reply" />
          <Problem text={error} />
          <View style={styles.pills}>
            <InboxButton label={isBusy ? 'Sending…' : 'Send Reply'} isPrimary isBusy={isBusy} onPress={() => void send()} />
            <InboxButton label="Reply with files" onPress={() => onForm(`/messages/thread/${thread}/reply`)} />
          </View>
        </View>
      ) : (
        <>
          <Problem text={error} />
          <Text style={[styles.text, { color: colors.textMuted }]}>This delivery is read-only. Use the linked workflow to act on the current data.</Text>
        </>
      )}
    </ScrollView>
  );
}

/** A new message starts from what it is about: pick a record, then write in the form it opens. */
function Compose({ said, onBack, onWrite }: { readonly said: string; readonly onBack: () => void; readonly onWrite: (path: string) => void }) {
  const { api } = useSession();
  const { colors } = useTheme();
  const [kind, setKind] = useState('');
  const [find, setFind] = useState('');
  const [asked, setAsked] = useState('');
  const [choices, setChoices] = useState<ComposeChoices | null>(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let isCurrent = true;
    setError('');
    api
      .json<ComposeChoices>(`/api/v1/messages/records?${new URLSearchParams({ type: kind, q: asked }).toString()}`)
      .then((answer) => {
        if (isCurrent) setChoices(answer);
      })
      .catch((cause: unknown) => {
        if (isCurrent) setError(describe(cause));
      });
    return () => {
      isCurrent = false;
    };
  }, [api, kind, asked]);

  const box = [styles.card, styles.padded, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }];
  const records = choices?.records ?? [];
  const drafts = choices?.drafts ?? [];
  return (
    <ScrollView contentContainerStyle={styles.page} keyboardShouldPersistTaps="handled">
      <BackLink label="All messages" onPress={onBack} />
      <Text style={[styles.subject, { color: colors.text }]} accessibilityRole="header">
        New Message
      </Text>
      <Text style={[styles.text, { color: colors.textMuted }]}>Choose what the message is about.</Text>
      <Said text={said} />
      <Problem text={error} />
      {!choices && !error ? <Loading label="Loading what you can write about" /> : null}
      {choices ? (
        <>
          <Select
            label="What the message is about"
            placeholder="Choose"
            hasEmptyChoice={false}
            value={choices.type}
            choices={choices.tabs.map((tab) => ({ value: tab.key, label: tab.label }))}
            onChange={(next) => {
              setFind('');
              setAsked('');
              setKind(next);
            }}
          />
          {choices.written ? (
            <InboxButton label="Write the message" isPrimary onPress={() => onWrite(writePath({ context_type: choices.type }))} />
          ) : (
            <>
              <DrawerInput value={find} onChangeText={setFind} onSubmitEditing={() => setAsked(find.trim())} returnKeyType="search" placeholder="Search by name…" accessibilityLabel="Search the records" />
              {records.map((record) => (
                <Pressable key={record.id} style={box} accessibilityRole="button" onPress={() => onWrite(writePath({ context_type: choices.type, context_id: record.id }))}>
                  <Text style={[styles.name, { color: colors.text }]}>{record.title}</Text>
                  <Text style={[styles.text, { color: colors.textMuted }]}>{[record.meta, record.status].filter(Boolean).join(' · ')}</Text>
                </Pressable>
              ))}
              {records.length === 0 ? (
                <Text style={[styles.text, { color: colors.textMuted }]}>{asked ? 'Nothing you can write about has that name.' : 'There is nothing of this kind you can write about.'}</Text>
              ) : null}
            </>
          )}
        </>
      ) : null}
      {drafts.length > 0 ? <Text style={[styles.name, { color: colors.text }]}>Drafts</Text> : null}
      {drafts.map((draft) => (
        <View key={draft.id} style={box}>
          <Text style={[styles.name, { color: colors.text }]}>{draft.subject || 'No subject yet'}</Text>
          <Text style={[styles.text, { color: colors.textMuted }]} numberOfLines={2}>
            {draft.body}
          </Text>
          <View style={styles.pills}>
            <InboxButton label="Continue" onPress={() => onWrite(writePath({ draft: draft.id }))} />
            <InboxButton label="Delete" onPress={() => onWrite(`${MESSAGES_URL}/new/drafts/${encodeURIComponent(draft.id)}/delete`)} />
          </View>
        </View>
      ))}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  page: { paddingHorizontal: 16, paddingTop: 14, paddingBottom: 32, gap: 10 },
  card: { borderWidth: 1, borderRadius: radius.lg, overflow: 'hidden' },
  padded: { padding: 14, gap: 6 },
  empty: { padding: 20, gap: 4 },
  thread: { padding: 14, gap: 3 },
  line: { flexDirection: 'row', alignItems: 'baseline', gap: 8 },
  grow: { flex: 1 },
  name: { fontFamily: fonts.bold, fontSize: 14, lineHeight: 19 },
  subject: { fontFamily: fonts.bold, fontSize: 18, lineHeight: 23 },
  text: { fontFamily: fonts.medium, fontSize: 13, lineHeight: 18 },
  small: { fontFamily: fonts.medium, fontSize: 12 },
  body: { fontFamily: fonts.regular, fontSize: 14, lineHeight: 20 },
  pills: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  reply: { gap: 8 },
});
