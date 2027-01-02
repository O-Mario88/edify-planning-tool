/**
 * The room a drawer has while the keyboard is up. Pure, so it is tested
 * without a device.
 */

/** Air kept above and below the card beside the keyboard. */
const AIR = 8;
/** The card is never taller than this share of the screen (84svh). */
const MAX_SHARE = 0.84;
/** Never squeezed shorter than this: its title, one field and its buttons. */
const LEAST = 220;

interface Shown {
  readonly platform: string;
  readonly windowHeight: number;
  /** The keyboard's top edge, in the window. */
  readonly screenY: number;
  readonly height: number;
  /** The system's bar at the foot, which Android leaves out of the height. */
  readonly bottomInset: number;
}

/** How much of the window's foot the keyboard covers. */
export function coveredBy({ platform, windowHeight, screenY, height, bottomInset }: Shown): number {
  if (platform === 'ios') {
    return Math.max(0, windowHeight - screenY);
  }
  return height > 0 ? height + bottomInset : 0;
}

/** The tallest the card may be with `covered` of the window's foot taken. */
export function cardHeight(windowHeight: number, covered: number, topInset: number): number {
  const most = windowHeight * MAX_SHARE;
  return covered === 0 ? most : Math.max(LEAST, Math.min(most, windowHeight - covered - topInset - AIR * 2));
}

/** How much of a page ending at `bottom` the keyboard covers: the tab bar under the page is covered first. */
export function overlapOf(covered: number, windowHeight: number, bottom: number): number {
  return Math.max(0, bottom - (windowHeight - covered));
}

/** How far the body scrolls to show a field at `top` whole; 0 when it already shows. */
export function scrollToShow(field: { readonly top: number; readonly height: number }, body: { readonly top: number; readonly height: number }): number {
  const above = field.top - (body.top + AIR);
  if (above < 0) {
    return above;
  }
  const below = field.top + field.height - (body.top + body.height - AIR);
  // A field taller than the body shows its start.
  return Math.max(0, Math.min(below, above));
}
