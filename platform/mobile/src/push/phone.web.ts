/** The app's web build has no native notifications: the web app has its own. */
import type { EdifyApi } from '../api/edifyApi';

export type PhoneState = 'on' | 'off' | 'blocked' | 'unavailable';
export const PHONE_WORDS: Readonly<Record<PhoneState, { button: string; line: string }>> = {
  on: { button: '', line: '' },
  off: { button: '', line: '' },
  blocked: { button: '', line: '' },
  unavailable: { button: '', line: 'Turn notifications on in the Edify web app.' },
};
export const showWhileOpen = (): void => undefined;
export const phoneState = async (_api: EdifyApi, _userId: string): Promise<PhoneState> => 'unavailable';
export const turnOn = async (_api: EdifyApi, _userId: string): Promise<PhoneState> => 'unavailable';
export const turnOff = async (_api: EdifyApi): Promise<void> => undefined;
export const endPhone = async (_api: EdifyApi): Promise<void> => undefined;
export const syncPhone = async (_api: EdifyApi, _userId: string): Promise<void> => undefined;
export const offerIsDue = async (): Promise<boolean> => false;
export const remindLater = async (): Promise<void> => undefined;
export const openPressed = async (_api: EdifyApi, _request: unknown): Promise<string> => '/notifications';
