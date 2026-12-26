import type { PageCell, PageColumn } from '../../gen/edify/screens/v1/page_pb';

/** The names beside the figures wrap down to this, and no further. */
const LEAST = 104;
/** A cell's side padding where the figures are drawn close together. */
export const CLOSE_SIDE = 8;

interface Room {
  readonly widths: readonly number[];
  /** Whether the cells' side padding is CLOSE_SIDE. */
  readonly isClose: boolean;
}

/** A figure's column as narrow as its heading, and its longest word, allow. */
function closeWidth(column: Pick<PageColumn, 'label'>, cells: readonly Pick<PageCell, 'text'>[]): number {
  const longest = Math.max(0, ...cells.flatMap((cell) => cell.text.split(/\s+/)).map((word) => word.length));
  return Math.ceil(Math.max(column.label.length * 8.4, longest * 7.6, 44) + CLOSE_SIDE * 2);
}

/**
 * Names beside figures (Planned and remaining): on a phone the names wrap so
 * that the figures show without scrolling, and where that is not enough the
 * figures move closer together. Any other table keeps its widths.
 */
export function leadRoom(
  widths: readonly number[],
  columns: readonly Pick<PageColumn, 'numeric' | 'label'>[],
  rows: readonly { readonly cells: readonly Pick<PageCell, 'text'>[] }[],
  room: number,
): Room {
  const [first = 0, ...rest] = widths;
  const isFigures = columns.length > 1 && !columns[0]?.numeric && columns.slice(1).every((column) => column.numeric);
  const wanted = sum(rest);
  if (!isFigures || room === 0 || first + wanted <= room) return { widths, isClose: false };
  if (room - wanted >= LEAST) return { widths: [room - wanted, ...rest], isClose: false };
  const close = rest.map((width, index) =>
    Math.min(width, closeWidth(columns[index + 1]!, rows.flatMap((row) => row.cells[index + 1] ?? []))),
  );
  return { widths: [Math.min(first, Math.max(LEAST, room - sum(close))), ...close], isClose: true };
}

function sum(widths: readonly number[]): number {
  return widths.reduce((total, width) => total + width, 0);
}
