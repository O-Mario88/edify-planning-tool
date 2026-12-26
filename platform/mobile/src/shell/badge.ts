/** The most a badge spells out, as on the web (lib/badgeCount.ts). */
const MOST_SHOWN = 99;

export function badgeCount(count: number): string {
  if (count <= 0) return '';
  return count > MOST_SHOWN ? `${MOST_SHOWN}+` : String(count);
}

/** The control's name with its unread figure, as the badge shows it. */
export function unreadName(label: string, count: number): string {
  const text = badgeCount(count);
  return text ? `${label}, ${text} unread` : label;
}
