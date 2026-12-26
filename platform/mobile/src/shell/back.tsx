/**
 * Going back: Android's Back button and the iPhone's swipe from the left
 * edge do the same thing. A screen with a step of its own (one loan over
 * the list of loans) goes back a step first; then the app goes back a page;
 * on the first page Android leaves the app, as it does in every app.
 */
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { Animated, BackHandler, PanResponder, Platform, StyleSheet, View, useWindowDimensions } from 'react-native';

import { isPageCovered } from '../ui/overPage';
import { isBackSwipe, startsBackSwipe } from './backSwipe';

type Step = () => void;
type Register = (step: Step) => () => void;

const BackContext = createContext<Register>(() => () => undefined);

const SETTLE_MS = 160;

/** While this screen is shown, going back runs `step` instead of leaving the page. */
export function useBackStep(step: Step | undefined): void {
  const register = useContext(BackContext);
  const latest = useRef(step);
  useEffect(() => {
    latest.current = step;
  });
  const isOn = step !== undefined;
  useEffect(() => (isOn ? register(() => latest.current?.()) : undefined), [isOn, register]);
}

/** The page under the top bar, which going back leaves. `onBack` is null on the first page. */
export function BackArea({ onBack, children }: { readonly onBack: Step | null; readonly children: ReactNode }) {
  const [steps, setSteps] = useState<readonly Step[]>([]);
  const register = useCallback<Register>((step) => {
    setSteps((now) => [...now, step]);
    return () => setSteps((now) => now.filter((other) => other !== step));
  }, []);
  const goBack = steps[steps.length - 1] ?? onBack;

  // Listened to once, not again for each page: the newest listener is asked
  // first, and an open menu's own must stay ahead of this one.
  const latest = useRef(goBack);
  useEffect(() => {
    latest.current = goBack;
  });
  useEffect(() => {
    const back = BackHandler.addEventListener('hardwareBackPress', () => {
      latest.current?.();
      return latest.current !== null;
    });
    return () => back.remove();
  }, []);

  return (
    <BackContext.Provider value={register}>
      {Platform.OS === 'ios' ? <SwipeArea goBack={goBack}>{children}</SwipeArea> : children}
    </BackContext.Provider>
  );
}

/**
 * The iPhone's swipe: the touch stays with the page until it moves sideways
 * from the left edge, so taps and scrolling there work. The page then follows
 * the finger, and goes back when let go far or fast enough.
 * With a form or sheet open it does nothing: that has its own way to close,
 * which asks before typed work is lost.
 */
function SwipeArea({ goBack, children }: { readonly goBack: Step | null; readonly children: ReactNode }) {
  const { width } = useWindowDimensions();
  const slide = useRef(new Animated.Value(0)).current;
  // Kept outside the responder: a new page brings a new one mid-touch.
  const from = useRef(0);
  const pan = useMemo(() => {
    const settle = () => Animated.timing(slide, { toValue: 0, duration: SETTLE_MS, useNativeDriver: true }).start();
    return PanResponder.create({
      onStartShouldSetPanResponderCapture: ({ nativeEvent }) => {
        from.current = nativeEvent.pageX;
        return false;
      },
      onMoveShouldSetPanResponderCapture: (_, move) => goBack !== null && !isPageCovered() && startsBackSwipe(from.current, move),
      onPanResponderTerminationRequest: () => false,
      onPanResponderMove: (_, { dx }) => slide.setValue(Math.max(0, dx)),
      onPanResponderRelease: (_, move) => {
        if (!goBack || !isBackSwipe(move, width)) {
          settle();
          return;
        }
        Animated.timing(slide, { toValue: width, duration: SETTLE_MS, useNativeDriver: true }).start(() => {
          goBack();
          slide.setValue(0);
        });
      },
      onPanResponderTerminate: settle,
    });
  }, [goBack, slide, width]);
  return (
    <View {...pan.panHandlers} style={styles.area}>
      <Animated.View style={[styles.area, { transform: [{ translateX: slide }] }]}>{children}</Animated.View>
    </View>
  );
}

const styles = StyleSheet.create({
  area: { flex: 1 },
});
