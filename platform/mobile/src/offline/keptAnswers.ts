/**
 * What the phone shows while it asks: the last answer it was given for a
 * page, then the new one in its place. Kept in the encrypted store under the
 * account, its country and the capacity it was read in, so nobody else
 * signing in on the phone, and not the same person in another role, is shown
 * it. It goes at sign-out, when another account signs in, when the server
 * refuses the page, and after three days without being read again.
 *
 * Money, approvals, messages, accounts and staff records are never kept:
 * they are always read as they stand. Every save is still checked by the
 * server against its own records, whatever the phone was showing.
 */
import { fromBinary, toBinary } from '@bufbuild/protobuf';
import type { DescMessage, MessageShape } from '@bufbuild/protobuf';

import { ApiError } from '../api/connect';
import type { OfflineStore } from './store';

export const KEPT_FOR_MS = 3 * 24 * 60 * 60 * 1000;
export const KEPT_AT_MOST = 80;
const LARGEST = 1_000_000;

const PAGES = [
  '/dashboard', '/country-planning-oversight', '/team-planning-oversight', '/partner-oversight', '/core-schools-oversight',
  '/cluster-oversight', '/country-map', '/team-performance', '/region', '/my-plan', '/planning', '/work-plan', '/calendar',
  '/todos', '/visits', '/trainings', '/schools', '/clusters', '/core-schools', '/projects', '/ia/dashboard', '/ia/analytics',
  '/my-targets', '/team-targets', '/priorities', '/public-holidays', '/help-center',
];
const NEVER = ['/projects/capacity', '/planning/visit-requests', '/planning/recent-changes', '/priorities/approvals'];
const under = (path: string, root: string) => path === root || path.startsWith(`${root}/`);

/** The name a page is kept under, or '' for one that is never kept. */
export function pageName(path: string, query: Readonly<Record<string, string>>): string {
  const bare = path.replace(/\/+$/, '');
  if (NEVER.some((root) => under(bare, root)) || !PAGES.some((root) => under(bare, root))) return '';
  if ('export' in query || 'download' in query) return '';
  const asked = Object.entries(query).filter(([, value]) => value !== '').sort(([a], [b]) => (a < b ? -1 : 1));
  return `page:${bare}?${new URLSearchParams(asked).toString()}`;
}

export interface KeptAnswer<T> {
  readonly answer: T;
  /** When it was read, in ms since the epoch. */
  readonly at: number;
}

export class KeptAnswers {
  constructor(
    private readonly store: OfflineStore,
    /** The account, with its country (offlineOwner). */
    private readonly owner: string,
    /** The role it works in, and whether that is an acting appointment. */
    private readonly capacity: string,
    private readonly now: () => number = Date.now,
  ) {}

  async read<D extends DescMessage>(name: string, schema: D): Promise<KeptAnswer<MessageShape<D>> | null> {
    const found = await this.store.keptAnswer(this.owner, this.capacity, name).catch(() => null);
    if (!found) return null;
    const age = this.now() - found.at;
    if (age < 0 || age > KEPT_FOR_MS) return null;
    try {
      return { answer: fromBinary(schema, found.body), at: found.at };
    } catch {
      return null; // another version of the app wrote it
    }
  }

  async write<D extends DescMessage>(name: string, schema: D, answer: MessageShape<D>): Promise<void> {
    const body = toBinary(schema, answer);
    if (body.length > LARGEST) return;
    const now = this.now();
    await this.store.keepAnswer(this.owner, this.capacity, name, body, now, now - KEPT_FOR_MS, KEPT_AT_MOST);
  }

  /** Reads a page before it is asked for, unless it was read within `fresh`. */
  async ahead<D extends DescMessage>(name: string, schema: D, ask: () => Promise<MessageShape<D>>, fresh: number, isKeepable: (answer: MessageShape<D>) => boolean): Promise<void> {
    const found = await this.read(name, schema);
    if (found && this.now() - found.at < fresh) return;
    const answer = await ask();
    if (isKeepable(answer)) await this.write(name, schema, answer);
  }

  drop(name: string): Promise<void> {
    return this.store.dropAnswer(this.owner, this.capacity, name);
  }
}

export interface KeptOptions<T> {
  /** The server refused the page: take it off the screen. */
  readonly refused?: () => void;
  readonly isKeepable?: (answer: T) => boolean;
}

const REFUSED = new Set(['permission_denied', 'not_found', 'unauthenticated']);

/**
 * Asks, showing what was kept until the answer comes. `show` is given the
 * time a kept answer was read, and 0 with the answer itself. An error is the
 * caller's to report; when the server refused the page, what was kept of it
 * is gone and `refused` is called to take it off the screen.
 */
export async function keptFirst<D extends DescMessage>(
  kept: KeptAnswers | null,
  name: string,
  schema: D,
  ask: () => Promise<MessageShape<D>>,
  show: (answer: MessageShape<D>, at: number) => void,
  options: KeptOptions<MessageShape<D>> = {},
): Promise<void> {
  if (!kept || !name) {
    show(await ask(), 0);
    return;
  }
  let isAnswered = false;
  void kept.read(name, schema).then((found) => {
    if (found && !isAnswered) show(found.answer, found.at);
  });
  try {
    const answer = await ask();
    isAnswered = true;
    show(answer, 0);
    if (options.isKeepable?.(answer) ?? true) void kept.write(name, schema, answer).catch(() => undefined);
  } catch (cause) {
    if (cause instanceof ApiError && REFUSED.has(cause.code)) {
      isAnswered = true;
      void kept.drop(name).catch(() => undefined);
      options.refused?.();
    }
    throw cause;
  }
}

/** When a kept answer was read, as a person says it: "14:05", "yesterday 14:05", "3 Dec 14:05". */
export function asOf(at: number, now: Date = new Date()): string {
  const then = new Date(at);
  const clock = `${String(then.getHours()).padStart(2, '0')}:${String(then.getMinutes()).padStart(2, '0')}`;
  const day = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((day(now) - day(then)) / 86_400_000);
  if (days <= 0) return clock;
  if (days === 1) return `yesterday ${clock}`;
  return `${then.getDate()} ${['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'][then.getMonth()]} ${clock}`;
}
