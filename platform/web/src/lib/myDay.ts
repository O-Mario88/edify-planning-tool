/**
 * The reader's own plan for the days ahead, kept on the phone so that it can
 * be read where there is no signal (lib/offlinePage lists it). It is under
 * the person it belongs to, is replaced each time it is read, and goes at
 * sign-out and when somebody else signs in.
 */
export const MY_DAY_KEY = 'edify_my_day';

/** The roles whose work is mostly planned meetings and visits. */
const KEEPS = new Set(['RegionalProgramLead', 'RegionalEducationTechnologyLead']);
/** How long a kept plan is not asked for again. */
const FRESH_MS = 2 * 60 * 1000;

export interface PlannedItem {
  readonly id: string;
  readonly title: string;
  readonly starts: string;
  readonly when: string;
  readonly place: string;
  readonly lines: readonly string[];
}

export interface KeptDay {
  readonly owner: string;
  readonly at: number;
  readonly items: readonly PlannedItem[];
}

export function keptDay(): KeptDay | null {
  try {
    const kept = JSON.parse(window.localStorage.getItem(MY_DAY_KEY) ?? 'null') as KeptDay | null;
    return kept && Array.isArray(kept.items) ? kept : null;
  } catch {
    return null;
  }
}

export function forgetDay(): void {
  try {
    window.localStorage.removeItem(MY_DAY_KEY);
  } catch {
    // No storage, so nothing was kept.
  }
}

/** Reads the plan and keeps it; what was kept stays when it cannot be read. */
export async function keepDay(owner: string, role: string, now = Date.now()): Promise<void> {
  const kept = keptDay();
  if (kept && kept.owner !== owner) forgetDay();
  if (!owner || !KEEPS.has(role)) return;
  if (kept?.owner === owner && now - kept.at < FRESH_MS) return;
  try {
    const answer = await fetch('/api/my-day', { cache: 'no-store' });
    if (!answer.ok) return;
    const { items } = (await answer.json()) as { items?: readonly PlannedItem[] };
    if (Array.isArray(items)) window.localStorage.setItem(MY_DAY_KEY, JSON.stringify({ owner, at: now, items } satisfies KeptDay));
  } catch {
    // No connection, or no room: the last one kept still stands.
  }
}
