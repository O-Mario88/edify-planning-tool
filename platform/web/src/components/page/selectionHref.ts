import type { PageSelectionAction } from '@/gen/edify/screens/v1/page_pb';
import { withDrawer } from '@/lib/feedPage';

/** A bar action's link: its drawer over this page, for the ticked rows. */
export function selectionHref(pageHref: string, action: Pick<PageSelectionAction, 'href' | 'param'>, ids: readonly string[]): string {
  const joint = action.href.includes('?') ? '&' : '?';
  return withDrawer(pageHref, `${action.href}${joint}${action.param}=${ids.map(encodeURIComponent).join(',')}`);
}
