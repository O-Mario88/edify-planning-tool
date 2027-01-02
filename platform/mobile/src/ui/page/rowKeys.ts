import type { PageRow } from '../../gen/edify/screens/v1/page_pb';

/** Stable identifier for a row so filtering, sorting or paging cannot attach details to a different record. */
function stableRowKey(row: PageRow): string {
  if (row.pickId) return `pick:${row.pickId}`;
  if (row.detailsHref) return `detail:${row.detailsHref}`;
  const linked = row.cells.find((cell) => cell.href);
  if (linked?.href) return `href:${linked.href}:${row.cells[0]?.text ?? ''}`;
  const signature = row.cells
    .map((cell) => cell.text.trim())
    .filter(Boolean)
    .slice(0, 3)
    .join('|');
  return signature ? `sig:${signature}` : 'row';
}

/** A key for each row, no two alike: a school with two visits has two rows that name the same school. */
export function rowKeysOf(rows: readonly PageRow[]): readonly string[] {
  const seen = new Map<string, number>();
  return rows.map((row) => {
    const key = stableRowKey(row);
    const before = seen.get(key) ?? 0;
    seen.set(key, before + 1);
    return before === 0 ? key : `${key}#${before + 1}`;
  });
}
