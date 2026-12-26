/** When a swipe from the left edge goes back. Pure, so it is tested without a device. */

interface Move {
  readonly dx: number;
  readonly dy: number;
  /** Points per millisecond. */
  readonly vx: number;
}

/** Let go past this share of the screen, it goes back however slow. */
const FAR = 0.35;
/** A flick goes back sooner. */
const FAST = 0.4;
const FLICK_FROM = 30;

/** How near the left edge the finger starts: the page's own side margin. */
const EDGE = 16;
/** Moved this far before it is called a swipe, so a tap that slips stays a tap. */
const SLIP = 6;

/** Whether a touch that began at `from` has turned into the swipe, and not a tap or a scroll. */
export function startsBackSwipe(from: number, { dx, dy }: Pick<Move, 'dx' | 'dy'>): boolean {
  return from <= EDGE && dx > SLIP && dx > Math.abs(dy);
}

export function isBackSwipe({ dx, dy, vx }: Move, width: number): boolean {
  const isSideways = dx > Math.abs(dy);
  return isSideways && (dx > width * FAR || (dx > FLICK_FROM && vx > FAST));
}
