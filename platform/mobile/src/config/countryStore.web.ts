/** The web build keeps its sign-in in memory only (tokenStore.web.ts), and so its country. */
let current: string | null = null;

export const countryStore = {
  load: async (): Promise<string | null> => current,
  save: async (value: string | null): Promise<void> => {
    current = value;
  },
};
