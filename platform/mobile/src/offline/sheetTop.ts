import { Platform } from 'react-native';

/**
 * The space a full page sheet leaves at its top. An iPhone's sheet starts
 * below the status bar; Android's fills the screen and runs under it, where
 * a Close button cannot be pressed.
 */
export function sheetTop(topInset: number): number {
  return Platform.OS === 'android' ? topInset : 0;
}
