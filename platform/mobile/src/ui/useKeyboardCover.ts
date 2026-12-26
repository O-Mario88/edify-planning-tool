import { useEffect, useState } from 'react';
import { Dimensions, Keyboard, LayoutAnimation, Platform } from 'react-native';
import type { KeyboardEvent } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import { isKeyboardOwned } from './keyboardOwner';
import { coveredBy } from './keyboardRoom';

const isIos = Platform.OS === 'ios';

/**
 * How much of the window's foot the keyboard covers now. Android draws the
 * app behind its keyboard since it went edge to edge, so nothing there makes
 * room by itself any more, in a drawer least of all. A page is told 0 while a
 * drawer over it has the keyboard.
 */
export function useKeyboardCover(asker: 'page' | 'sheet' = 'sheet'): number {
  const { bottom } = useSafeAreaInsets();
  const [covered, setCovered] = useState(0);
  useEffect(() => {
    const show = ({ endCoordinates, duration }: KeyboardEvent) => {
      if (asker === 'page' && isKeyboardOwned()) {
        return;
      }
      if (isIos && duration > 0) {
        LayoutAnimation.configureNext({ duration, update: { type: 'keyboard' } });
      }
      setCovered(
        coveredBy({
          platform: Platform.OS,
          windowHeight: Dimensions.get('window').height,
          screenY: endCoordinates.screenY,
          height: endCoordinates.height,
          bottomInset: bottom,
        }),
      );
    };
    const shown = Keyboard.addListener(isIos ? 'keyboardWillChangeFrame' : 'keyboardDidShow', show);
    const hidden = Keyboard.addListener(isIos ? 'keyboardWillHide' : 'keyboardDidHide', () => setCovered(0));
    return () => {
      shown.remove();
      hidden.remove();
    };
  }, [asker, bottom]);
  return covered;
}
