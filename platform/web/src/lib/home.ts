/**
 * The country this copy of Edify serves. Each country runs a copy of its own:
 * its server is told the country in EDIFY_COUNTRY (as the gateway beside it
 * is), and the root layout passes it to the browser on the page's own
 * element. With neither, the copy is Uganda's.
 */
export interface HomeCountry {
  readonly code: string;
  readonly name: string;
  readonly currency: string;
  readonly timeZone: string;
  readonly dialCode: string;
  readonly bounds: { readonly minLat: number; readonly maxLat: number; readonly minLng: number; readonly maxLng: number };
}

export const UGANDA: HomeCountry = {
  code: 'UG',
  name: 'Uganda',
  currency: 'UGX',
  timeZone: 'Africa/Kampala',
  dialCode: '256',
  bounds: { minLat: -1.6, maxLat: 4.4, minLng: 29.4, maxLng: 35.2 },
};

export function readHome(raw: string | undefined): HomeCountry {
  if (!raw?.trim()) return UGANDA;
  const given = JSON.parse(raw) as HomeCountry;
  // Half a country would show one country's money on another's clock.
  if (!given.code || !given.name || !given.currency || !given.timeZone || !given.bounds) throw new Error('EDIFY_COUNTRY is not complete');
  const { code, name, currency, timeZone, dialCode, bounds } = given;
  return { code, name, currency, timeZone, dialCode, bounds };
}

let cached: HomeCountry | undefined;

export function home(): HomeCountry {
  cached ??= readHome(typeof document === 'undefined' ? process.env.EDIFY_COUNTRY : document.documentElement.dataset.country);
  return cached;
}

/** The layout's attribute: nothing for Uganda, whose pages stay as they are. */
export function homeAttribute(): string | undefined {
  return home() === UGANDA ? undefined : JSON.stringify(home());
}

/** "Kampala", "Addis Ababa": the city a country's clock is named after. */
export function clockCity(zone: string = home().timeZone): string {
  return (zone.split('/').pop() ?? '').replaceAll('_', ' ');
}

export function isUganda(): boolean {
  return home().code === 'UG';
}
