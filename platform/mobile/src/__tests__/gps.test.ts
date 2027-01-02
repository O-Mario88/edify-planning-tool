import * as Location from 'expo-location';

import { captureGps } from '../offline/gps';

jest.mock('expo-location', () => ({ Accuracy: { BestForNavigation: 6 }, watchPositionAsync: jest.fn(async () => ({ remove: () => undefined })) }));

test('a capture never waits on Google’s Location Accuracy dialog', async () => {
  const capture = captureGps({} as never, () => undefined);
  capture.stop();
  await capture.result;
  expect(jest.mocked(Location.watchPositionAsync).mock.calls[0][0]).toMatchObject({ mayShowUserSettingsDialog: false });
});
