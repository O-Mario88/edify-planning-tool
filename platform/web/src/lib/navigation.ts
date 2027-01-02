/**
 * Where a person is along a route, from its road line and its turns. The phone
 * app keeps the same rules (platform/mobile/src/screens/route/navigation.ts).
 */
interface Point {
  lat: number;
  lng: number;
}

export interface Progress {
  /** The leg being travelled, and the turn that comes next on it. */
  leg: number;
  step: number;
  /** Metres to that turn; 0 when it is where the person is. */
  metersToTurn: number;
  /** Metres travelled along the line, and metres away from it. */
  along: number;
  off: number;
}

/** Further than this from the line, the person has left the route. */
export const OFF_ROUTE_METERS = 180;
/** A turn this close behind or under the person is still the one to read. */
const AT_TURN_METERS = 20;
/** How far back a new position may fall: a phone's position wanders. */
const WANDER_METERS = 100;

/** A point as metres east and north of another; good over one route. */
function metersFrom(origin: Point, p: Point): [number, number] {
  const perDegree = 111_320;
  return [(p.lng - origin.lng) * perDegree * Math.cos((origin.lat * Math.PI) / 180), (p.lat - origin.lat) * perDegree];
}

/**
 * How far along the line a position is. Where the road is travelled both ways
 * the part already passed (before `after`) is not matched again.
 */
export function placeOnLine(path: readonly Point[], at: Point, after = 0): { along: number; off: number; length: number } {
  let length = 0;
  const near: { along: number; off: number }[] = [];
  for (let i = 1; i < path.length; i++) {
    const [ax, ay] = metersFrom(at, path[i - 1]!);
    const [bx, by] = metersFrom(at, path[i]!);
    const [dx, dy] = [bx - ax, by - ay];
    const size = Math.hypot(dx, dy);
    const from = size ? Math.min(1, Math.max(0, (after - length) / size)) : 0;
    const t = size ? Math.min(1, Math.max(from, -(ax * dx + ay * dy) / (size * size))) : 0;
    if (length + size >= after) near.push({ along: length + t * size, off: Math.hypot(ax + t * dx, ay + t * dy) });
    length += size;
  }
  const best = Math.min(...near.map((n) => n.off));
  const found = near.find((n) => n.off <= best + AT_TURN_METERS);
  return found ? { ...found, length } : { along: length, off: 0, length };
}

/** The next turn for a position on the route, or null when it has none to give. */
export function progressOf(path: readonly Point[], legs: readonly (readonly { distance_meters: number }[])[], at: Point, before?: Progress): Progress | null {
  const measured = legs.flat().reduce((sum, s) => sum + s.distance_meters, 0);
  if (path.length < 2 || measured <= 0) return null;
  const { along, off, length } = placeOnLine(path, at, Math.max(0, (before?.along ?? 0) - WANDER_METERS));
  // The line is drawn a little simpler than the road was measured.
  const scale = length / measured;
  let start = 0;
  let last: Progress | null = null;
  for (const [leg, steps] of legs.entries()) {
    for (const [step, { distance_meters }] of steps.entries()) {
      last = { leg, step, metersToTurn: Math.max(0, start - along), along, off };
      if (start >= along - AT_TURN_METERS) return last;
      start += distance_meters * scale;
    }
  }
  return last;
}
