/*
 * Which pages may be loaded before they are asked for, and when a phone or a
 * computer can afford it. Money, approvals, messages, settings and staff
 * records are never loaded ahead: they are always read as they stand when
 * they are opened (the gateway keeps the same list: internal/readcache).
 */
const PAGES = [
  '/dashboard', '/country-planning-oversight', '/team-planning-oversight', '/partner-oversight', '/core-schools-oversight',
  '/cluster-oversight', '/country-map', '/team-performance', '/region', '/my-plan', '/planning', '/work-plan', '/calendar',
  '/todos', '/visits', '/trainings', '/schools', '/clusters', '/core-schools', '/projects', '/ia/dashboard', '/ia/analytics',
  '/my-targets', '/team-targets', '/priorities', '/public-holidays', '/help-center',
];
const NEVER = ['/projects/capacity', '/planning/visit-requests', '/planning/recent-changes', '/priorities/approvals'];
/** A last part that hands over a file or does something is not a page. */
const NOT_A_PAGE = /(^|[/._-])(export|download|print|csv|xlsx|pdf|delete|remove|logout)([/._?-]|$)/i;

const under = (path: string, root: string) => path === root || path.startsWith(`${root}/`);

/** The address to load for a link, or null when it is not to be loaded ahead. */
export function aheadOf(href: string | null | undefined, here: string): string | null {
  if (!href?.startsWith('/') || href.startsWith('//')) return null;
  const address = href.split('#')[0] ?? '';
  const path = (address.split('?')[0] ?? '').replace(/\/+$/, '');
  if (!path || path === here.replace(/\/+$/, '')) return null;
  if (NOT_A_PAGE.test(address) || NEVER.some((root) => under(path, root))) return null;
  return PAGES.some((root) => under(path, root)) ? address : null;
}

export interface Device {
  readonly onLine?: boolean;
  readonly deviceMemory?: number;
  readonly connection?: { readonly saveData?: boolean; readonly effectiveType?: string };
}

/**
 * What the device can afford: 'pages' loads the usual next pages while
 * nothing else happens; 'pointed' only the one being pointed at or touched;
 * 'nothing' when data is being saved or the network is very slow.
 */
export function affords(device: Device): 'pages' | 'pointed' | 'nothing' {
  if (device.onLine === false || device.connection?.saveData) return 'nothing';
  const network = device.connection?.effectiveType;
  if (network === 'slow-2g' || network === '2g') return 'nothing';
  if (network === '3g' || (device.deviceMemory !== undefined && device.deviceMemory < 4)) return 'pointed';
  return 'pages';
}
