/**
 * A page's scrolling body with something to type in. While the keyboard is
 * up it ends where the keyboard starts, so its last field and button can be
 * scrolled to, and the field being typed in is brought into view.
 */
import { useEffect, useRef, useState } from 'react';
import type { ComponentRef, RefObject } from 'react';
import { Dimensions, Platform, ScrollView, StyleSheet, View } from 'react-native';
import type { NativeScrollEvent, NativeSyntheticEvent, ScrollViewProps } from 'react-native';

import { overlapOf } from './keyboardRoom';
import { useKeyboardCover } from './useKeyboardCover';
import { useShowField } from './useShowField';

interface FormScrollProps extends ScrollViewProps {
  readonly ref?: RefObject<ComponentRef<typeof ScrollView> | null>;
  /** In a sheet of its own. An iPhone's sheet is measured from its own top, so there the system makes the room. */
  readonly isInSheet?: boolean;
}

export function FormScroll({ ref, isInSheet = false, onScroll, style, children, ...props }: FormScrollProps) {
  const isSystems = isInSheet && Platform.OS === 'ios';
  const own = useRef<ComponentRef<typeof ScrollView>>(null);
  const body = ref ?? own;
  const frame = useRef<ComponentRef<typeof View>>(null);
  const offset = useRef(0);
  const covered = useKeyboardCover(isInSheet ? 'sheet' : 'page');
  const [overlap, setOverlap] = useState(0);
  const showField = useShowField({ body, offset, covered: isSystems ? 0 : covered });

  useEffect(() => {
    if (covered === 0 || isSystems) {
      setOverlap(0);
      return undefined;
    }
    let isCurrent = true;
    frame.current?.measureInWindow((_x, top, _width, height) => {
      if (isCurrent) {
        setOverlap(overlapOf(covered, Dimensions.get('window').height, top + height));
      }
    });
    return () => {
      isCurrent = false;
    };
  }, [covered, isSystems]);

  function trackScroll(event: NativeSyntheticEvent<NativeScrollEvent>) {
    offset.current = event.nativeEvent.contentOffset.y;
    onScroll?.(event);
  }

  return (
    <View ref={frame} collapsable={false} style={styles.frame}>
      <ScrollView
        keyboardShouldPersistTaps="handled"
        scrollEventThrottle={16}
        {...props}
        ref={body}
        style={[style, { marginBottom: overlap }]}
        onScroll={trackScroll}
        onLayout={showField}
        onFocus={showField}
        automaticallyAdjustKeyboardInsets={isSystems}
      >
        {children}
      </ScrollView>
    </View>
  );
}

const styles = StyleSheet.create({ frame: { flex: 1 } });
