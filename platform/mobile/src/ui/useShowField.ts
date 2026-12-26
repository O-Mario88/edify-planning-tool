import { useCallback, useEffect } from 'react';
import type { ComponentRef, RefObject } from 'react';
import { Keyboard, Platform, TextInput } from 'react-native';
import type { ScrollView } from 'react-native';

import { scrollToShow } from './keyboardRoom';

interface Showing {
  readonly body: RefObject<ComponentRef<typeof ScrollView> | null>;
  /** How far the body is scrolled now. */
  readonly offset: RefObject<number>;
  /** How much of the window the keyboard covers; 0 while it is down. */
  readonly covered: number;
}

/**
 * Brings the field being typed in into the body. The caller runs it when the
 * body's height or the focus changes. An iPhone names a box of several lines
 * as the one being typed in only after its keyboard starts to rise, so it is
 * looked for again once the keyboard is up.
 */
export function useShowField({ body, offset, covered }: Showing): () => void {
  const show = useCallback(() => {
    if (covered === 0) {
      return;
    }
    const field = TextInput.State.currentlyFocusedInput();
    const list = body.current?.getNativeScrollRef();
    if (!field || !list) {
      return;
    }
    list.measureInWindow((_x, top, _width, height) =>
      field.measureInWindow((_fieldX, fieldTop, _fieldWidth, fieldHeight) => {
        const pixels = scrollToShow({ top: fieldTop, height: fieldHeight }, { top, height });
        if (pixels !== 0) {
          body.current?.scrollTo({ y: Math.max(0, offset.current + pixels), animated: true });
        }
      }),
    );
  }, [body, offset, covered]);

  useEffect(() => {
    if (Platform.OS !== 'ios') {
      return undefined;
    }
    const shown = Keyboard.addListener('keyboardDidShow', show);
    return () => shown.remove();
  }, [show]);
  return show;
}
