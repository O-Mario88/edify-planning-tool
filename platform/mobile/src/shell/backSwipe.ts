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

export function isBackSwipe({ dx, dy, vx }: Move, width: number): boolean {
  const isSideways = dx > Math.abs(dy);
  return isSideways && (dx > width * FAR || (dx > FLICK_FROM && vx > FAST));
}
