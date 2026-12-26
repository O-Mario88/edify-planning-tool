/**
 * Who makes room for the keyboard: the drawer when one is open, the page
 * when none is. The page behind a drawer hears the same keyboard, and would
 * scroll away from where the reader left it.
 */
import { useEffect } from 'react';

let open = 0;

/** While this is on screen, the page behind leaves the keyboard alone. */
export function useKeyboardOwner(): void {
  useEffect(() => {
    open += 1;
    return () => {
      open -= 1;
    };
  }, []);
}

export function isKeyboardOwned(): boolean {
  return open > 0;
}
