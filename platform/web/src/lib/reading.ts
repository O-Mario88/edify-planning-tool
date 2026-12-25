/** A document's active reading time in words, as the reading tracker says it. */
export function durationLabel(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds || 0));
  const minutes = Math.floor(total / 60);
  return minutes ? `${minutes}m ${total % 60}s` : `${total % 60}s`;
}

/** Whether the reading asked for is done. Agreeing is recorded separately. */
export function readingStatus(active: number, required: number): string {
  if (!required) return 'Not monitored';
  if (active >= required) return 'Completed reading';
  return active > 0 ? 'Partial read' : 'Did not read';
}

/** How much of the required time has been read, 0 to 100. */
export function readingProgress(active: number, required: number): number {
  return required ? Math.min(100, Math.round((active / required) * 100)) : 0;
}

/** A reader who has not touched the page for this long is not counted as reading. */
export const IDLE_MS = 120_000;

/** Seconds count only on a visible, focused page its reader used within the idle window. */
export function isReading(visible: boolean, focused: boolean, sinceActivityMs: number): boolean {
  return visible && focused && sinceActivityMs <= IDLE_MS;
}
