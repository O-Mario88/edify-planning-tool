import { Platform } from 'react-native';

/** Digits with a minus and a point. The iPhone's number pads have no minus, and Android has no keyboard by the iPhone's name. */
export const SIGNED_NUMBER = Platform.OS === 'ios' ? 'numbers-and-punctuation' : 'numeric';
