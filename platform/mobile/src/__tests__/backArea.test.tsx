import { act } from 'react';
import { BackHandler, Text } from 'react-native';
import { createRoot } from 'test-renderer';

import { BackArea, useBackStep } from '../shell/back';

function Loan({ onBack }: { readonly onBack: () => void }) {
  useBackStep(onBack);
  return <Text>One loan</Text>;
}

/** Presses Android's Back: the newest listener is asked first, as the system does. */
let listeners: Parameters<typeof BackHandler.addEventListener>[1][] = [];
const pressBack = async () => {
  let isTaken = false;
  await act(async () => {
    isTaken = [...listeners].reverse().some((listener) => listener({} as never));
  });
  return isTaken;
};

beforeEach(() => {
  listeners = [];
  jest.spyOn(BackHandler, 'addEventListener').mockImplementation((_, listener) => {
    listeners.push(listener);
    return { remove: () => (listeners = listeners.filter((other) => other !== listener)) };
  });
});
afterEach(() => jest.restoreAllMocks());

describe('Android’s Back button', () => {
  it('goes back a page, and leaves the app only from the first', async () => {
    const root = createRoot();
    const onBack = jest.fn();
    await act(async () => root.render(<BackArea onBack={onBack}>{null}</BackArea>));
    expect(await pressBack()).toBe(true);
    expect(onBack).toHaveBeenCalledTimes(1);
    await act(async () => root.render(<BackArea onBack={null}>{null}</BackArea>));
    expect(await pressBack()).toBe(false);
  });

  it('closes what is open over the page before leaving the page', async () => {
    const root = createRoot();
    const [onBack, onClose] = [jest.fn(), jest.fn()];
    await act(async () =>
      root.render(
        <BackArea onBack={onBack}>
          <Loan onBack={onClose} />
        </BackArea>,
      ),
    );
    await pressBack();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onBack).not.toHaveBeenCalled();
    await act(async () => root.render(<BackArea onBack={onBack}>{null}</BackArea>));
    await pressBack();
    expect(onBack).toHaveBeenCalledTimes(1);
  });
});
