import type { PageAction, PageRow } from '../../gen/edify/screens/v1/page_pb';

/**
 * The cell that names a row, and the actions tapping it offers: only where
 * the row leads nowhere else (no link, nothing to open under it) and has
 * actions of its own.
 */
export function nameActions(row: PageRow): { readonly index: number; readonly actions: readonly PageAction[] } | null {
  if (row.details.length > 0 || row.detailBlocks.length > 0 || row.detailsHref !== '' || row.cells.some((cell) => cell.href !== '')) {
    return null;
  }
  const actions = row.cells.flatMap((cell) => cell.actions);
  const index = row.cells.findIndex((cell) => cell.text.trim() !== '' && cell.actions.length === 0);
  return actions.length > 0 && index >= 0 ? { index, actions } : null;
}
