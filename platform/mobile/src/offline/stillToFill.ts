import type { QueuedForm, SavedForm } from './store';

/**
 * A planned visit is completed once. A form filled in on this phone is not
 * offered again: it shows how far it got until it is sent, then leaves the
 * list. A copy kept on a later day was offered again by the server (the work
 * came back), so it is.
 */
export function stillToFill(kept: readonly SavedForm[], queued: readonly QueuedForm[]): { readonly forms: SavedForm[]; readonly filled: QueuedForm[] } {
  const latest = new Map<string, QueuedForm>();
  for (const form of queued) {
    const other = latest.get(form.path);
    if (!other || other.createdAt < form.createdAt) latest.set(form.path, form);
  }
  const forms: SavedForm[] = [];
  const filled: QueuedForm[] = [];
  for (const form of kept) {
    const done = latest.get(form.path);
    if (!done || (done.status === 'synced' && form.keptOn > dayOf(done.updatedAt))) forms.push(form);
    else if (done.status !== 'synced') filled.push(done);
  }
  return { forms, filled };
}

/** The phone's own day, as `keptOn` is written. */
function dayOf(at: number): string {
  const day = new Date(at);
  return `${day.getFullYear()}-${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`;
}
