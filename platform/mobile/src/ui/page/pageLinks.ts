/**
 * Where a page's links lead and which of its link tabs a phone shows. Pure,
 * so it is tested without a device.
 */
import type { PageLinkTab } from '../../gen/edify/screens/v1/page_pb';

const MY_PLAN = '/my-plan';

/** A tab's width: its words at 12px and its sides (PageLinkTabsView). */
const tabWidth = (label: string): number => 24 + Math.ceil(label.length * 7.2);

/** The tabs a phone's rail shows: the first, and the open one (or the second).
 * Where the two do not fit whole in `room`, the open one alone. */
export function railTabs(tabs: readonly PageLinkTab[], room = Infinity): { shown: PageLinkTab[]; rest: PageLinkTab[] } {
  const open = Math.max(tabs.findIndex((tab) => tab.active), 0);
  const pair = new Set([0, open > 0 ? open : 1]);
  const wide = [...pair].reduce((sum, index) => sum + tabWidth(tabs[index]?.label ?? ''), 0);
  const keep = wide > room ? new Set([open]) : pair;
  return {
    shown: tabs.filter((_, index) => keep.has(index)),
    rest: tabs.filter((_, index) => !keep.has(index)),
  };
}

/** The school whose profile a path is, or ''. The closed register and the
 * school file upload are pages of their own. */
export function schoolOf(pathname: string): string {
  const school = /^\/schools\/([^/]+)$/.exec(pathname)?.[1] ?? '';
  return school === 'closed' || school === 'upload' ? '' : decodeURIComponent(school);
}

/** Where a save sends its reader on to, or '' when that is the page they are on. */
export function onwardFrom(path: string, redirect: string): string {
  if (!redirect) {
    return '';
  }
  const url = new URL(redirect, 'http://edify.local');
  const own = url.pathname.replace(/\/+$/, '') === path.replace(/\/+$/, '');
  return own && !url.search ? '' : url.pathname + url.search;
}

/** Whether a link asks for a file (a page's own Export, or a document) rather
 * than a page: the phone opens it on the web, which downloads it. */
export function asksForFile(params: URLSearchParams): boolean {
  return Boolean(params.get('export')?.trim()) || ['csv', 'xlsx', 'excel', 'docx'].includes((params.get('format') ?? '').trim().toLowerCase());
}

export interface PlanningDrawerLink {
  /** The school's record id or its School ID; the drawer takes either. */
  readonly schoolId: string;
  readonly kind: 'schedule' | 'assign';
}

/** The planning drawers the app draws natively, by the path that opens them. */
const PLANNING_DRAWERS: Readonly<Record<string, PlanningDrawerLink['kind']>> = {
  '/planning/schedule-modal': 'schedule',
  '/planning/assign-partner-modal': 'assign',
};

/** The school's own planning drawer a link opens, or null: without a school the same address is the form for a group. */
export function planningDrawerOf(href: string): PlanningDrawerLink | null {
  const url = new URL(href, 'http://edify.local');
  const kind = PLANNING_DRAWERS[url.pathname.replace(/\/$/, '')];
  const schoolId = url.searchParams.get('school_id') ?? '';
  return kind && schoolId ? { schoolId, kind } : null;
}

/** The drawer an address opens on top of its page ("#drawer=<its path>"), or ''. */
export function drawerOf(url: string): string {
  const named = /#drawer=(.+)$/.exec(url)?.[1] ?? '';
  try {
    const path = decodeURIComponent(named);
    return /^\/[^/]/.test(path) ? path : '';
  } catch {
    return '';
  }
}

/** The part of a page an address leads to ("#completion-reviews"), or ''. */
export function anchorOf(url: string): string {
  return /#([a-z][a-z0-9-]*)$/.exec(url)?.[1] ?? '';
}

/** Where an address sends its reader on to, still at the part of the page the first link named. */
export function keepAnchor(redirect: string, anchor: string): string {
  return anchor ? `${redirect.split('#')[0]}#${anchor}` : redirect;
}

/** Addresses that are only ever a drawer over the page that links them (the web's DRAWER_PATH). */
const DRAWER_ONLY = /^\/(?:my-targets\/area-drawer|my-professional-development\/request|programme-rollout\/schools|training-summary\/schools|activities\/[^/]+\/complete)\/?$/;

export function isDrawerOnly(pathname: string): boolean {
  return DRAWER_ONLY.test(pathname);
}

/** A form's address opened on its own (a notice's link): the form over the page it belongs to, as on the web (drawerParent). */
export function overItsPage(url: string): string {
  const path = url.split(/[?#]/)[0];
  const over = path.startsWith('/training-summary/') ? MY_PLAN : path.replace(/\/$/, '').replace(/\/[^/]*$/, '') || '/home';
  return `${over}#drawer=${encodeURIComponent(url)}`;
}

/** The web page an activity's drawer belongs to: its activity page. */
export function webPageFor(href: string): string {
  const url = new URL(href, 'http://edify.local');
  const activity = /^\/(?:my-plan|activities)\/([^/]+)\/.+$/.exec(url.pathname);
  if (activity && activity[1] !== 'export-drawer') {
    return `${MY_PLAN}/${activity[1]}`;
  }
  if (url.pathname === `${MY_PLAN}/export-drawer` || url.pathname.endsWith('-modal')) {
    url.searchParams.delete('action');
    const query = url.searchParams.toString();
    return query ? `${MY_PLAN}?${query}` : MY_PLAN;
  }
  return url.pathname + url.search;
}


/** Whether a row shows for the page's chips: a chip left on its "all"
 * value, or one naming the row's own key, shows it (the web's x-show
 * `cat === 'all' || cat === '<the row's>'`). */
export function isShownFor(keys: Readonly<Record<string, string>>, chosen: Readonly<Record<string, string>>): boolean {
  return Object.entries(chosen).every(([name, value]) => value === 'all' || value === '' || keys[name] === undefined || keys[name] === value);
}

/** A path to one of the bar's drawers with the ticked rows, as one
 * comma-joined value (the feed sends a "…_ids" list on as one per row). */
export function selectionPath(action: { readonly href: string; readonly param: string }, picked: readonly string[]): string {
  return `${action.href}?${action.param}=${picked.map(encodeURIComponent).join(',')}`;
}
