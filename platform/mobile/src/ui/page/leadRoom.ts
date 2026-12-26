import type { PageColumn } from '../../gen/edify/screens/v1/page_pb';

/** The words beside the figures wrap down to this, and no further. */
const LEAST = 120;

/**
 * Names beside figures (Planned and remaining): on a phone the names wrap so
 * that the figures show without scrolling. Any other table keeps its widths.
 */
export function leadRoom(widths: readonly number[], columns: readonly Pick<PageColumn, 'numeric'>[], room: number): readonly number[] {
  const [first = 0, ...rest] = widths;
  const isFigures = columns.length > 1 && !columns[0]?.numeric && columns.slice(1).every((column) => column.numeric);
  if (!isFigures || room === 0) return widths;
  const left = room - rest.reduce((sum, width) => sum + width, 0);
  return [Math.min(first, Math.max(LEAST, left)), ...rest];
}
