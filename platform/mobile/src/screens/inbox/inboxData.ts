/**
 * What the Messages and Notifications screens ask for and where a notice
 * leads. Pure, so it is tested without a device.
 */
import { home } from '../../config/homeCountry';

export const MESSAGES_URL = '/messages';
export const NOTIFICATIONS_URL = '/notifications';

export interface ThreadMessage {
  readonly id: string;
  readonly senderId: string;
  readonly senderName: string;
  readonly body: string;
  readonly isSystemGenerated: boolean;
  readonly createdAt: string;
  readonly attachments: readonly { readonly id: string; readonly name: string; readonly size: number; readonly href: string }[] | null;
}

export interface ThreadDetail {
  readonly id: string;
  readonly subject: string;
  readonly priority: string;
  readonly starred: boolean;
  readonly archived: boolean;
  readonly contextLabel?: string;
  readonly canReply: boolean;
  readonly participants: readonly string[];
  readonly messages: readonly ThreadMessage[];
}

/** What a new message may be about, and what was begun and not sent. */
export interface ComposeChoices {
  readonly type: string;
  readonly tabs: readonly { readonly key: string; readonly label: string }[];
  readonly records: readonly { readonly id: string; readonly title: string; readonly meta: string; readonly status: string }[] | null;
  readonly drafts: readonly { readonly id: string; readonly subject: string; readonly body: string }[] | null;
  /** The kind has no records to pick from: what it is about is written in the form. */
  readonly written: boolean;
}

/** What a Messages address opens: the list, one conversation, a message's conversation, or a new message. */
export type InboxView =
  | { readonly kind: 'list' }
  | { readonly kind: 'thread'; readonly id: string }
  | { readonly kind: 'message'; readonly id: string }
  | { readonly kind: 'compose' };

export function isInboxUrl(url: string): boolean {
  return /^\/messages\/?(?:[^/]+\/?)?$/.test(url.split(/[?#]/)[0]);
}

export function inboxView(url: string): InboxView {
  const { pathname, searchParams } = new URL(url, 'http://edify.local');
  const message = /^\/messages\/([^/]+)\/?$/.exec(pathname)?.[1];
  if (message) return { kind: 'message', id: decodeURIComponent(message) };
  const thread = searchParams.get('thread');
  if (thread) return { kind: 'thread', id: thread };
  return searchParams.get('compose') === '1' ? { kind: 'compose' } : { kind: 'list' };
}

/** The form a new message is written in. */
export function writePath(query: Readonly<Record<string, string>>): string {
  return `${MESSAGES_URL}/new?${new URLSearchParams(query).toString()}`;
}

/** Whether a notice's link is one of this app's pages; an outside address goes to the browser. */
export function noticeTarget(route: string): string {
  return /^\/(?![/\\])/.test(route.trim()) ? route.trim() : '';
}

/** When a message was written, in the country's time, as the inbox lists it. */
export function whenWritten(iso: string): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return '';
  return at.toLocaleString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', timeZone: home().timeZone });
}
