import type { CachedSchool, QueuedCapture } from './store';

const WAITS: ReadonlySet<string> = new Set(['saved_offline', 'pending_sync', 'syncing', 'awaiting_review', 'conflict']);

/** The schools whose location was captured on this phone and is not accepted yet. */
export function waitingSchools(captures: readonly QueuedCapture[]): ReadonlySet<string> {
  return new Set(captures.filter((c) => c.target === 'school' && c.lat !== null && WAITS.has(c.status)).map((c) => c.schoolId));
}

/** What a list says of a school's location. */
export function locationWords(school: Pick<CachedSchool, 'lat' | 'locationStatus'>, isWaiting: boolean): string {
  if (isWaiting) return 'Location captured, not accepted yet';
  if (school.lat === null) return 'GPS location not captured';
  return school.locationStatus === 'verified' ? 'Verified location' : 'Location not yet verified';
}
