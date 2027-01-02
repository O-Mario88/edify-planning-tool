/** Where the phone keeps the country it signed in to, beside the sign-in itself. */
import * as SecureStore from 'expo-secure-store';

const KEY = 'edify.country';

export const countryStore = {
  load: (): Promise<string | null> => SecureStore.getItemAsync(KEY),
  save: (value: string | null): Promise<void> => (value === null ? SecureStore.deleteItemAsync(KEY) : SecureStore.setItemAsync(KEY, value)),
};
