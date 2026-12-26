/**
 * Where a page's links lead and which of its link tabs a phone shows. Pure,
 * so it is tested without a device.
 */
import type { PageLinkTab } from '../../gen/edify/screens/v1/page_pb';

const MY_PLAN = '/my-plan';

/** The tabs a phone's rail shows: the first, and the open one (or the second). */
export function railTabs(tabs: readonly PageLinkTab[]): { shown: PageLinkTab[]; rest: PageLinkTab[] } {
  const open = tabs.findIndex((tab) => tab.active);
  const keep = new Set([0, open > 0 ? open : 1]);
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

/** Addresses that are only ever a drawer over the page that links them (the web's DRAWER_PATH). */
const DRAWER_ONLY = /^\/(?:my-targets\/area-drawer|my-professional-development\/request|programme-rollout\/schools|training-summary\/schools)\/?$/;

export function isDrawerOnly(pathname: string): boolean {
  return DRAWER_ONLY.test(pathname);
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
