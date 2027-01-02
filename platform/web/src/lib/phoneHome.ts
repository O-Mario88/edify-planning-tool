/**
 * A role's own Home on a phone (components/phone/PhoneHome for the Regional
 * EdTech Lead, PhoneRoleHome for the others): how the page's answer reads in
 * a phone's width. Pure, so it is tested apart from the pages.
 */
import type { PageAction, PageBlock, PageListItem, PageMetric, PageRow } from '@/gen/edify/screens/v1/page_pb';

import { home } from './home';

/** A Home whose to-dos and dates stand side by side (backend internal/edtech, sideBySide). */
export function isPairedHome(blocks: readonly PageBlock[]): boolean {
  return blocks.some((block) => block.group === 'home-pair');
}

/** What is asked, and which: "Renew the agreement: Kampala Computers". */
export function splitTodo(text: string): { title: string; detail: string } {
  const at = text.indexOf(': ');
  return at < 0 ? { title: text, detail: '' } : { title: text.slice(0, at), detail: text.slice(at + 2) };
}

const KINDS: readonly [RegExp, string, string][] = [
  [/report/i, 'report', 'Write'],
  [/repair|fault|vendor/i, 'repair', 'Ask'],
  [/agreement/i, 'agreement', 'Renew'],
  [/follow up/i, 'follow', 'Follow up'],
];

/** The to-do's icon, and the word its row ends in. */
export function kindOf(title: string): { kind: string; verb: string } {
  const [, kind = 'other', verb = 'Open'] = KINDS.find(([is]) => is.test(title)) ?? [];
  return { kind, verb };
}

const SHORT: Readonly<Record<string, string>> = {
  'Assigned schools reached': 'Schools reached',
  'Core fully supported': 'Core supported',
  'Training attendances': 'Training attendances',
  'Schools using technology': 'Using devices',
};

/** A figure for a tile a quarter of the phone wide: "79/104". */
export function shortFigure(label: string, value: string): { label: string; value: string } {
  return { label: SHORT[label] ?? label, value: value.replace(' of ', '/') };
}

export function barOf(fraction: number): string {
  return `${Math.round(Math.min(Math.max(fraction, 0), 1) * 100)}%`;
}

/** The part of the country's day, as /home greets (backend internal/home, greeting). */
export function greetingAt(now: Date, timeZone: string = home().timeZone): string {
  const hour = Number(new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone }).format(now));
  return hour < 12 ? 'Good morning' : hour < 17 ? 'Good afternoon' : 'Good evening';
}

/** One row of a Home's card: what it is about, and what to do. */
export interface HomeRow {
  readonly kind: string;
  readonly title: string;
  readonly detail: string;
  readonly tone: 'info' | 'caution' | 'alert' | 'good';
  readonly tag?: { readonly text: string; readonly tone: string } | undefined;
  readonly due?: string | undefined;
  /** Where the words lead. */
  readonly href: string;
  /** Where the verb leads; the same place when there is one. */
  readonly act: string;
  readonly verb: string;
  /** The button's full words, for a screen reader. */
  readonly say: string;
}

const VERBS: Readonly<Record<string, string>> = { 'Send reminder': 'Remind', 'Schedule a call': 'Call', 'Record repayment': 'Record' };

/** A button's words in the space a row has for them: a long one would squeeze the row's own. */
export function shortVerb(label: string): string {
  return VERBS[label] ?? (label.length > 13 ? 'Open' : label);
}

export function todoRow(row: PageRow, resolve: (href: string) => string): HomeRow {
  const [what, by] = row.cells;
  const { title, detail } = splitTodo(what?.text ?? '');
  const { kind, verb } = kindOf(title);
  const tone = rowTone(by?.tone);
  const href = resolve(what?.href ?? '');
  return { kind, title, detail, tone, due: by && by.text !== 'No date' ? `${tone === 'alert' ? 'Late since' : 'By'} ${by.text}` : undefined, href, act: href, verb, say: verb };
}

/** The tones of cells, badges and lists as a Home's. */
export function rowTone(tone: string | undefined): HomeRow['tone'] {
  if (tone === 'danger' || tone === 'alert' || tone === 'none') return 'alert';
  if (tone === 'warning' || tone === 'caution' || tone === 'replan') return 'caution';
  return tone === 'success' || tone === 'good' || tone === 'verified' ? 'good' : 'info';
}

/** The pages that are a role's own Home beside the EdTech Lead's. */
export type RoleHome = 'program' | 'officer' | 'lender';

const ROLE_HOMES = ['/dashboard', '/business-transformation/overview', '/mfi-portal/dashboard'];

/** Whether a page may be one, before the reader's role is asked for. */
export function mayBeRoleHome(path: string): boolean {
  return ROLE_HOMES.includes(path.replace(/\/$/, ''));
}

export function roleHomeOf(path: string, role: string, blocks: readonly PageBlock[]): RoleHome | null {
  // A page with no figures says something else (no appointment yet).
  if (!blocks.some((block) => block.kind.case === 'strip')) return null;
  switch (path.replace(/\/$/, '')) {
    case '/dashboard':
      return role === 'RegionalProgramLead' ? 'program' : null;
    case '/business-transformation/overview':
      return role === 'BusinessTransformationOfficer' ? 'officer' : null;
    case '/mfi-portal/dashboard':
      return role.startsWith('Mfi') ? 'lender' : null;
    default:
      return null;
  }
}

type HrefOf = (action: PageAction) => string;
type Resolve = (href: string) => string;

/** An entry of a list block: an issue, or a thing of today's. */
export function listRow(item: PageListItem, resolve: Resolve, hrefOf: HrefOf): HomeRow {
  const [first, second] = item.actions.filter((action) => action.enabled);
  const [badge] = item.badges;
  const own = resolve(item.href);
  const act = first ? hrefOf(first) : own;
  return {
    kind: 'issue',
    title: item.title,
    detail: item.lines[0] ?? '',
    tone: rowTone(item.tone),
    tag: badge ? { text: badge.text, tone: rowTone(badge.tone) } : undefined,
    due: /\bdue (\d+ \w{3})/.exec(item.lines[1] ?? '')?.[1],
    href: own || (second ? hrefOf(second) : act),
    act,
    verb: first ? shortVerb(first.label) : '',
    say: first?.label ?? '',
  };
}

/** A row of a to-do table: what is named first, why, a date badge, the button. */
export function needRow(row: PageRow, resolve: Resolve, hrefOf: HrefOf): HomeRow {
  const [what, why] = row.cells;
  const by = row.cells.find((cell) => cell.badge);
  const action = row.cells.flatMap((cell) => cell.actions).find((x) => x.enabled);
  const href = resolve(what?.href ?? '');
  const act = action ? hrefOf(action) : href;
  return { kind: 'need', title: what?.text ?? '', detail: why?.text ?? '', tone: rowTone(by?.tone), due: by && /\w/.test(by.text) ? by.text : undefined, href, act, verb: action ? shortVerb(action.label) : '', say: action?.label ?? '' };
}

/** A lender's loan: the school, its number, what is left and what is due. */
export function loanRow(row: PageRow, columns: readonly string[], resolve: Resolve): HomeRow {
  const of = (label: string) => {
    const text = row.cells[columns.indexOf(label)]?.text ?? '';
    return /\w/.test(text) ? text : '';
  };
  const [school] = row.cells;
  const state = row.cells.flatMap((cell) => cell.pills)[0];
  const left = of('Principal left');
  const href = resolve(school?.href ?? '');
  return { kind: 'loan', title: school?.text ?? '', detail: [of('Number'), left && left !== '0' && `${left} left`].filter(Boolean).join(' · '), tone: row.tone === 'overdue' ? 'alert' : 'info', tag: state ? { text: state.text, tone: rowTone(state.tone) } : undefined, href, act: href, verb: '', say: '' };
}

/** The figures a phone has room for, those with something to say first. */
export function shownFigures(metrics: readonly PageMetric[], most: number): PageMetric[] {
  const said = metrics.filter((metric) => /\w/.test(metric.value));
  const kept = new Set([...said, ...metrics.filter((metric) => !said.includes(metric))].slice(0, most));
  return metrics.filter((metric) => kept.has(metric));
}

const TILES: Readonly<Record<string, string>> = { 'Use checked at the school': 'Use checked', 'Collected of what was due': 'Collected of due', 'Still due this month': 'Due this month' };

/** A tile's words and colour. */
export function tileOf(metric: PageMetric): { label: string; value: string; spoken: string; tone: string } {
  const tone = rowTone(metric.tone);
  return { label: TILES[metric.label] ?? metric.label, value: metric.value.replace(' of ', '/'), spoken: [`${metric.label}: ${metric.value}`, metric.helper].filter(Boolean).join('. '), tone: tone === 'good' ? 'info' : tone };
}
