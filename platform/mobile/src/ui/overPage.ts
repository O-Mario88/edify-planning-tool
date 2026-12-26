/**
 * Whether something is open over the page: a form, a sheet, the map. The
 * page behind hears the same keyboard and the same touches (a Modal's touches
 * reach what drew it), so it would scroll away from where the reader left it,
 * or go back a page and take a half-written form with it. Every Modal says
 * when it is open.
 */
import { useEffect } from 'react';

let open = 0;

/** While `isOpen`, the page behind leaves the keyboard and the swipe back alone. */
export function useOverPage(isOpen = true): void {
  useEffect(() => {
    if (!isOpen) {
      return undefined;
    }
    open += 1;
    return () => {
      open -= 1;
    };
  }, [isOpen]);
}

export function isPageCovered(): boolean {
  return open > 0;
}
