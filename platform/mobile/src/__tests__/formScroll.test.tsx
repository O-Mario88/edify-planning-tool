import { act } from 'react';
import { Keyboard, Text } from 'react-native';
import { createRoot } from 'test-renderer';

import { useKeyboardOwner } from '../ui/keyboardOwner';
import { useKeyboardCover } from '../ui/useKeyboardCover';

jest.mock('react-native-safe-area-context', () => ({ useSafeAreaInsets: () => ({ top: 0, bottom: 0, left: 0, right: 0 }) }));

let listeners: { name: string; run: (event: never) => void }[] = [];
const keyboard = (name: RegExp, event: object = {}) =>
  act(async () => listeners.filter((listener) => name.test(listener.name)).forEach((listener) => listener.run(event as never)));

beforeEach(() => {
  listeners = [];
  jest.spyOn(Keyboard, 'addListener').mockImplementation((name, run) => {
    const listener = { name, run: run as (event: never) => void };
    listeners.push(listener);
    return { remove: () => (listeners = listeners.filter((other) => other !== listener)) } as never;
  });
});
afterEach(() => jest.restoreAllMocks());

const seen: Record<string, number> = {};
function Page() {
  seen.page = useKeyboardCover('page');
  return null;
}
function Form() {
  useKeyboardOwner();
  seen.form = useKeyboardCover();
  return <Text>A form over the page</Text>;
}
const up = { duration: 0, endCoordinates: { screenY: 500, height: 300, screenX: 0, width: 400 } };

it('the page makes room for the keyboard only while no form is over it', async () => {
  const root = createRoot();
  await act(async () => root.render(<Page />));
  await keyboard(/ChangeFrame|DidShow/, up);
  expect(seen.page).toBeGreaterThan(0);
  await keyboard(/Hide/);
  expect(seen.page).toBe(0);

  await act(async () =>
    root.render(
      <>
        <Page />
        <Form />
      </>,
    ),
  );
  await keyboard(/ChangeFrame|DidShow/, up);
  expect(seen.form).toBeGreaterThan(0);
  expect(seen.page).toBe(0);
});
