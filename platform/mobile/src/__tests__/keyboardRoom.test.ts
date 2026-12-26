import { cardHeight, coveredBy, scrollToShow } from '../ui/keyboardRoom';
import { isBackSwipe } from '../shell/backSwipe';

describe('a form beside the keyboard', () => {
  test('Android’s height leaves out the bar at the foot, the iPhone’s top edge does not', () => {
    expect(coveredBy({ platform: 'android', windowHeight: 915, screenY: 915, height: 300, bottomInset: 24 })).toBe(324);
    expect(coveredBy({ platform: 'ios', windowHeight: 874, screenY: 538, height: 336, bottomInset: 34 })).toBe(336);
    expect(coveredBy({ platform: 'ios', windowHeight: 874, screenY: 874, height: 336, bottomInset: 34 })).toBe(0);
  });

  test('the card, and so its Save and Cancel, fits above the keyboard', () => {
    const [window, covered, top] = [874, 336, 62];
    const card = cardHeight(window, covered, top);
    expect(top + card).toBeLessThan(window - covered);
    expect(cardHeight(window, 0, top)).toBeCloseTo(window * 0.84);
  });

  test('a covered field scrolls into the body and one in view stays', () => {
    const body = { top: 150, height: 250 };
    expect(scrollToShow({ top: 200, height: 40 }, body)).toBe(0);
    expect(scrollToShow({ top: 420, height: 40 }, body)).toBe(68);
    expect(scrollToShow({ top: 100, height: 40 }, body)).toBe(-58);
    expect(scrollToShow({ top: 300, height: 400 }, body)).toBe(142);
  });
});

describe('the iPhone’s swipe back', () => {
  test('goes back when far or quick, and not when short, slow or downward', () => {
    expect(isBackSwipe({ dx: 200, dy: 10, vx: 0.05 }, 402)).toBe(true);
    expect(isBackSwipe({ dx: 60, dy: 10, vx: 0.8 }, 402)).toBe(true);
    expect(isBackSwipe({ dx: 60, dy: 10, vx: 0.1 }, 402)).toBe(false);
    expect(isBackSwipe({ dx: 150, dy: 300, vx: 0.9 }, 402)).toBe(false);
  });
});
