import { RefreshInbox } from '@/components/blocks/RefreshInbox';
import type { Metadata } from 'next';
import { revalidatePath } from 'next/cache';
import { notFound, redirect } from 'next/navigation';

import { MessagingService } from '@/gen/edify/messaging/v1/messaging_pb';
import type { ListThreadsResponse, ThreadRow } from '@/gen/edify/messaging/v1/messaging_pb';
import { PageDrawerService } from '@/gen/edify/screens/v1/drawer_pb';
import { Badge } from '@/components/blocks/Badge';
import { Card } from '@/components/blocks/Card';
import { PageHeader } from '@/components/blocks/PageHeader';
import { Pager } from '@/components/blocks/Pager';
import { TabRail } from '@/components/blocks/TabRail';
import { NotMovedYet } from '@/components/page/NotMovedYet';
import { asReader } from '@/lib/auth';
import { environment } from '@/lib/environment';
import { gatewayClient, isNotFound, isUnavailable, messageOf } from '@/lib/gateway';
import { withDrawer } from '@/lib/feedPage';
import { home } from '@/lib/home';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import {
  MESSAGES_PATH,
  contextTone,
  inboxPager,
  inboxTabs,
  messagesHeader,
  messagesQuery,
  messagesRequest,
  sortHidden,
} from '@/lib/messagesInbox';

export const metadata: Metadata = { title: 'Messages — Edify' };

type Search = Promise<Record<string, string | string[] | undefined>>;

interface ThreadMessage {
  id: string;
  senderId: string;
  senderName: string;
  body: string;
  isSystemGenerated: boolean;
  createdAt: string;
  attachments: { id: string; name: string; size: number; href: string }[] | null;
}

interface ThreadDetail {
  id: string;
  subject: string;
  priority: string;
  isSystemGenerated: boolean;
  starred: boolean;
  archived: boolean;
  contextLabel?: string;
  canReply: boolean;
  participants: string[];
  messages: ThreadMessage[];
}

/** What a new message may be about, and what was begun and not sent. */
interface ComposeChoices {
  type: string;
  tabs: { key: string; label: string }[];
  records: { id: string; title: string; meta: string; status: string }[];
  drafts: { id: string; subject: string; body: string; updatedAt: string }[];
  /** The kind has no records to pick from: what it is about is written in the form. */
  written: boolean;
}

const threadHref = (threadId: string, error = '') =>
  `${MESSAGES_PATH}?thread=${encodeURIComponent(threadId)}${error ? `&error=${encodeURIComponent(error)}` : ''}`;

async function sendReplyAction(formData: FormData) {
  'use server';
  const threadId = String(formData.get('thread_id') ?? '').trim();
  const body = String(formData.get('body') ?? '').trim();
  if (!threadId || !body) return;
  const refused = await asReader(async (token) => {
    try {
      const answer = await gatewayClient(PageDrawerService, token).saveDrawer({ path: `/messages/thread/${encodeURIComponent(threadId)}/reply`, values: { body } });
      return answer.saved ? '' : answer.error || 'The reply was not sent. Try again.';
    } catch (error) {
      return messageOf(error, 'The reply was not sent. Try again.');
    }
  });
  revalidatePath(MESSAGES_PATH);
  redirect(threadHref(threadId, refused));
}

async function updateThreadStateAction(formData: FormData) {
  'use server';
  const threadId = String(formData.get('thread_id') ?? '').trim();
  const action = String(formData.get('state_action') ?? '').trim();
  if (!threadId || !action) return;
  const refused = await asReader(async (token) => {
    try {
      await gatewayJson(`/api/v1/messages/threads/${encodeURIComponent(threadId)}/state`, token, { method: 'POST', body: { action } });
      return '';
    } catch (error) {
      if (error instanceof GatewayHttpError && error.status !== 401) return error.message;
      throw error;
    }
  });
  revalidatePath(MESSAGES_PATH);
  redirect(action === 'archive' && !refused ? MESSAGES_PATH : threadHref(threadId, refused));
}

function ThreadItem({ row }: { row: ThreadRow }) {
  return (
    <li>
      <a
        href={row.href}
        aria-current={row.selected ? 'true' : undefined}
        className={`flex gap-3 px-4 py-3 hover:bg-[var(--edify-surface-muted)] ${row.selected ? 'bg-[var(--brand-primary-soft)]' : ''}`}
        data-thread={row.id}
      >
        <span
          aria-hidden
          className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-[var(--edify-surface-muted)] text-[12px] font-bold text-[var(--edify-text-muted)]"
        >
          {row.isSystem ? '⚙' : row.initials}
        </span>
        <span className="min-w-0 flex-1">
          <span className="flex items-baseline justify-between gap-2">
            <span className={`truncate ${row.unread ? 'font-bold' : 'font-semibold'} text-[var(--edify-text)]`}>{row.senderName}</span>
            <time dateTime={row.lastAt} className="shrink-0 text-[length:var(--edify-text-micro-size)] text-[var(--edify-text-muted)]">
              {row.lastAtLabel}
            </time>
          </span>
          <span className={`block truncate text-[var(--edify-text)] ${row.unread ? 'font-semibold' : ''}`}>{row.subject}</span>
          <span className="block truncate text-[length:var(--edify-text-label-size)] text-[var(--edify-text-muted)]">{row.snippet}</span>
          {row.contextBadge || row.priorityBadge || row.starred || row.unread ? (
            <span className="mt-1 flex flex-wrap items-center gap-1.5">
              {row.unread ? <span className="sr-only">Unread</span> : null}
              {row.contextBadge ? <Badge tone={contextTone(row.contextTone)}>{row.contextBadge}</Badge> : null}
              {row.priorityBadge ? <Badge tone={contextTone(row.priorityTone)}>{row.priorityBadge}</Badge> : null}
              {row.starred ? <span aria-label="Starred">★</span> : null}
            </span>
          ) : null}
        </span>
      </a>
    </li>
  );
}

function SortForm({ answer }: { answer: ListThreadsResponse }) {
  return (
    <form method="get" action={MESSAGES_PATH} className="flex items-center gap-2">
      {Object.entries(sortHidden(answer)).map(([name, value]) => (
        <input key={name} type="hidden" name={name} value={value} />
      ))}
      <label htmlFor="messages-sort" className="sr-only">
        Sort conversations
      </label>
      <select
        id="messages-sort"
        name="sort"
        defaultValue={answer.sorts.find((s) => s.selected)?.value ?? answer.sort}
        className="h-8 rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface)] px-2 text-[12px] font-bold"
      >
        {answer.sorts.map((s) => (
          <option key={s.value} value={s.value}>
            {s.label}
          </option>
        ))}
      </select>
      <button type="submit" className="h-8 rounded-[var(--radius-control)] border border-[var(--edify-border)] px-3 text-[12px] font-bold">
        Sort
      </button>
    </form>
  );
}

function Refused({ text }: { text: string }) {
  return (
    <p role="alert" className="rounded-[var(--radius-control)] border border-[#fecdd3] bg-[#fff1f2] px-3 py-2 text-[12px] font-semibold text-[#be123c]">
      {text}
    </p>
  );
}

/** A new message starts from what it is about: pick a record, then write in the drawer it opens. */
function ComposePanel({ choices, search }: { choices: ComposeChoices; search: string }) {
  const here = `${MESSAGES_PATH}?compose=1&type=${encodeURIComponent(choices.type)}`;
  const write = (query: Record<string, string>) => withDrawer(here, `/messages/new?${new URLSearchParams(query).toString()}`);
  const box = 'block rounded-[var(--radius-control)] border border-[var(--edify-border)] px-3 py-2 hover:bg-[var(--edify-surface-muted)]';
  return (
    <Card label="New Message">
      <div className="space-y-4">
        <div className="flex items-center justify-between">
          <h2 className="text-[length:var(--edify-text-heading-size)] font-semibold">New Message</h2>
          <a href={MESSAGES_PATH} className="text-[12px] font-bold text-[var(--edify-text-muted)] hover:underline">
            Cancel
          </a>
        </div>
        <p className="text-[13px] text-[var(--edify-text-muted)]">Choose what the message is about.</p>
        <nav aria-label="What the message is about" className="flex flex-wrap gap-2">
          {choices.tabs.map((tab) => (
            <a
              key={tab.key}
              href={`${MESSAGES_PATH}?compose=1&type=${encodeURIComponent(tab.key)}`}
              aria-current={tab.key === choices.type ? 'page' : undefined}
              className={`inline-flex min-h-8 items-center rounded-[var(--radius-control)] border px-3 text-[12px] font-bold ${tab.key === choices.type ? 'border-[var(--brand-primary)] bg-[var(--brand-primary-soft)] text-[var(--brand-primary-text)]' : 'border-[var(--edify-border)]'}`}
            >
              {tab.label}
            </a>
          ))}
        </nav>
        {choices.written ? (
          <a href={write({ context_type: choices.type })} className={`${box} font-semibold`}>
            Write the message
          </a>
        ) : (
          <>
            <form method="get" action={MESSAGES_PATH} className="flex items-center gap-2">
              <input type="hidden" name="compose" value="1" />
              <input type="hidden" name="type" value={choices.type} />
              <label htmlFor="compose-search" className="sr-only">
                Search the records
              </label>
              <input
                id="compose-search"
                name="find"
                type="search"
                defaultValue={search}
                placeholder="Search by name…"
                className="h-10 w-full rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface)] px-3 text-[13px]"
              />
              <button type="submit" className="h-10 rounded-[var(--radius-control)] border border-[var(--edify-border)] px-4 text-[13px] font-bold">
                Search
              </button>
            </form>
            {choices.records.length ? (
              <ul className="space-y-2" aria-label="Records">
                {choices.records.map((record) => (
                  <li key={record.id}>
                    <a href={write({ context_type: choices.type, context_id: record.id })} className={box}>
                      <span className="block text-[13px] font-semibold text-[var(--edify-text)]">{record.title}</span>
                      <span className="block text-[12px] text-[var(--edify-text-muted)]">{[record.meta, record.status].filter(Boolean).join(' · ')}</span>
                    </a>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-[13px] text-[var(--edify-text-muted)]">
                {search ? 'Nothing you can write about has that name.' : 'There is nothing of this kind you can write about.'}
              </p>
            )}
          </>
        )}
        {choices.drafts.length ? (
          <section className="space-y-2 border-t border-[var(--edify-border)] pt-3">
            <h3 className="text-[13px] font-semibold">Drafts</h3>
            <ul className="space-y-2">
              {choices.drafts.map((draft) => (
                <li key={draft.id} className="flex items-center gap-2">
                  <a href={write({ draft: draft.id })} className={`${box} min-w-0 flex-1`}>
                    <span className="block truncate text-[13px] font-semibold text-[var(--edify-text)]">{draft.subject || 'No subject yet'}</span>
                    <span className="block truncate text-[12px] text-[var(--edify-text-muted)]">{draft.body}</span>
                  </a>
                  <a href={withDrawer(here, `/messages/new/drafts/${encodeURIComponent(draft.id)}/delete`)} aria-label={`Delete the draft ${draft.subject}`} className="text-[12px] font-bold text-[var(--edify-text-muted)] hover:underline">
                    Delete
                  </a>
                </li>
              ))}
            </ul>
          </section>
        ) : null}
      </div>
    </Card>
  );
}

function OpenConversation({ detail, errorMessage }: { detail: ThreadDetail | null; errorMessage: string }) {
  if (!detail) {
    return (
      <Card label="Conversation">
        <p className="text-[var(--edify-text-muted)]">Choose a conversation to read it, or start a new message.</p>
      </Card>
    );
  }
  const control = 'inline-flex h-8 items-center rounded-[var(--radius-control)] border border-[var(--edify-border)] px-3 text-[12px] font-bold';
  return (
    <Card label="Conversation">
      <div className="space-y-4">
        {errorMessage ? <Refused text={errorMessage} /> : null}
        <div className="flex flex-wrap items-start justify-between gap-2 border-b border-[var(--edify-border)] pb-3">
          <div>
            <h2 className="text-[length:var(--edify-text-heading-size)] font-semibold text-[var(--edify-text)]">{detail.subject}</h2>
            <p className="text-[12px] text-[var(--edify-text-muted)]">
              Participants: {detail.participants.join(', ')}
            </p>
            {detail.contextLabel ? <p className="text-[12px] text-[var(--edify-text-muted)]">About: {detail.contextLabel}</p> : null}
          </div>
          <div className="flex items-center gap-2">
            <a href={withDrawer(threadHref(detail.id), `/messages/new?forward=${encodeURIComponent(detail.id)}`)} className={control}>
              Forward
            </a>
            <form action={updateThreadStateAction}>
              <input type="hidden" name="thread_id" value={detail.id} />
              <input type="hidden" name="state_action" value={detail.starred ? 'unstar' : 'star'} />
              <button
                type="submit"
                className={control}
              >
                {detail.starred ? '★ Starred' : '☆ Star'}
              </button>
            </form>
            <form action={updateThreadStateAction}>
              <input type="hidden" name="thread_id" value={detail.id} />
              <input type="hidden" name="state_action" value={detail.archived ? 'unarchive' : 'archive'} />
              <button
                type="submit"
                className={control}
              >
                {detail.archived ? 'Unarchive' : 'Archive'}
              </button>
            </form>
          </div>
        </div>

        <ul className="space-y-3" aria-label="Messages in conversation">
          {detail.messages.map((m) => (
            <li key={m.id} id={`message-${m.id}`} className="rounded-[var(--radius-surface)] border border-[var(--edify-border)] bg-[var(--edify-surface-muted)]/40 p-3">
              <div className="flex items-baseline justify-between gap-2">
                <span className="text-[13px] font-bold text-[var(--edify-text)]">{m.senderName}</span>
                <time dateTime={m.createdAt} className="text-[11px] text-[var(--edify-text-muted)]">
                  {new Date(m.createdAt).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short', timeZone: home().timeZone })}
                </time>
              </div>
              <p className="mt-1 whitespace-pre-wrap text-[13px] text-[var(--edify-text)]">{m.body}</p>
              {m.attachments?.length ? (
                <ul className="mt-2 flex flex-wrap gap-2" aria-label="Files">
                  {m.attachments.map((file) => (
                    <li key={file.id}>
                      <a href={file.href} className={control}>
                        {file.name}
                      </a>
                    </li>
                  ))}
                </ul>
              ) : null}
            </li>
          ))}
        </ul>

        {!detail.canReply ? (
          <p className="rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface-muted)] px-3 py-2 text-[12px] font-semibold text-[var(--edify-text-muted)]">
            This delivery is read-only. Use the linked workflow to act on the current data.
          </p>
        ) : (
          <form action={sendReplyAction} className="space-y-2 border-t border-[var(--edify-border)] pt-3">
            <input type="hidden" name="thread_id" value={detail.id} />
            <label htmlFor="reply-body" className="block text-[12px] font-bold text-[var(--edify-text)]">
              Reply
            </label>
            <textarea
              id="reply-body"
              name="body"
              required
              rows={3}
              placeholder="Write your reply…"
              className="w-full rounded-[var(--radius-control)] border border-[var(--edify-border)] bg-[var(--edify-surface)] p-3 text-[13px]"
            />
            <button
              type="submit"
              className="inline-flex h-9 items-center rounded-[var(--radius-control)] bg-[var(--brand-primary)] px-4 text-[13px] font-bold text-white"
            >
              Send Reply
            </button>
            <a href={withDrawer(threadHref(detail.id), `/messages/thread/${encodeURIComponent(detail.id)}/reply`)} className="ml-3 text-[12px] font-bold text-[var(--edify-text-muted)] hover:underline">
              Reply with files
            </a>
          </form>
        )}
      </div>
    </Card>
  );
}

/*
 * Native Go-backed Messages inbox & conversation reader (Step 3C):
 * lists threads via MessagingService.ListThreads and opens, replies, composes,
 * stars, and archives natively via Go /api/v1/messages/* with zero Django handoffs.
 */
export default async function MessagesPage({ searchParams }: { searchParams: Search }) {
  const rawParams = await searchParams;
  const query = messagesQuery(rawParams);
  const composeOpen = rawParams.compose === '1';
  const errorMessage = typeof rawParams.error === 'string' ? rawParams.error : '';
  const find = typeof rawParams.find === 'string' ? rawParams.find : '';
  const kind = typeof rawParams.type === 'string' ? rawParams.type : '';
  const existingWebUrl = environment().existingWebUrl;

  const answer = await asReader(async (token): Promise<ListThreadsResponse | null> => {
    try {
      return await gatewayClient(MessagingService, token).listThreads(messagesRequest(query));
    } catch (error) {
      if (isNotFound(error)) notFound();
      if (isUnavailable(error)) return null;
      throw error;
    }
  });
  if (answer === null) return <NotMovedYet href={`${existingWebUrl}${MESSAGES_PATH}`} />;

  const threadId = query.thread || answer.selectedThreadId;
  let openDetail: ThreadDetail | null = null;
  let choices: ComposeChoices | null = null;

  if (composeOpen) {
    choices = await asReader((token) => gatewayJson<ComposeChoices>(`/api/v1/messages/records?${new URLSearchParams({ type: kind, q: find }).toString()}`, token));
  } else if (threadId) {
    openDetail = await asReader(async (token) => {
      try {
        return await gatewayJson<ThreadDetail>(`/api/v1/messages/threads/${encodeURIComponent(threadId)}`, token);
      } catch {
        return null;
      }
    });
  }

  const { rail, counts } = inboxTabs(answer);
  const pager = inboxPager(answer);
  return (
    <div className="mx-auto max-w-[1500px] space-y-3 px-4 pb-24 pt-4 sm:px-6 lg:pb-8" data-page={MESSAGES_PATH}>
      <RefreshInbox />
      <PageHeader header={messagesHeader(answer)} hrefOf={(action) => action.href} />
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <TabRail rail={rail} counts={counts} />
        <SortForm answer={answer} />
      </div>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <div className="lg:col-span-5">
          <Card flush label="Conversations">
            {answer.threads.length ? (
              <ul className="divide-y divide-[var(--edify-border)]">
                {answer.threads.map((row) => (
                  <ThreadItem key={row.id} row={row} />
                ))}
              </ul>
            ) : (
              <div className="px-4 py-6">
                <p className="font-semibold text-[var(--edify-text)]">{answer.emptyTitle}</p>
                <p className="text-[var(--edify-text-muted)]">{answer.emptyMessage}</p>
              </div>
            )}
            {pager ? <Pager pager={pager} /> : null}
          </Card>
        </div>
        <div className="space-y-4 lg:col-span-7">
          {choices ? <ComposePanel choices={choices} search={find} /> : <OpenConversation detail={openDetail} errorMessage={errorMessage} />}
          {answer.messageRules.length ? (
            <Card label="Message Rules">
              <h3 className="mb-2 text-[13px] font-semibold">Message Rules</h3>
              <ul className="space-y-1.5">
                {answer.messageRules.map((rule) => (
                  <li key={rule} className="flex items-start gap-2 text-[length:var(--edify-text-label-size)] font-semibold text-[var(--edify-text-muted)]">
                    <span aria-hidden className="text-[var(--brand-primary-text)]">
                      ✓
                    </span>
                    {rule}
                  </li>
                ))}
              </ul>
            </Card>
          ) : null}
        </div>
      </div>
    </div>
  );
}
