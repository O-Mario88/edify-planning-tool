/**
 * The country the person works in. Every country has a copy of Edify of its
 * own behind one address: the app asks there which country an email address
 * belongs to before it signs in, names that country on every call, and shows
 * that country's money, clock and map limits. Where nothing answers the
 * question (a copy that stands alone) the app is Uganda's and names none.
 */
import type { FetchLike } from '../api/connect';
import { countryStore } from './countryStore';

export interface HomeCountry {
  readonly code: string;
  readonly name: string;
  readonly currency: string;
  readonly timeZone: string;
  readonly bounds: { readonly minLat: number; readonly maxLat: number; readonly minLng: number; readonly maxLng: number };
}

export const UGANDA: HomeCountry = {
  code: 'UG', name: 'Uganda', currency: 'UGX', timeZone: 'Africa/Kampala', bounds: { minLat: -1.6, maxLat: 4.4, minLng: 29.4, maxLng: 35.2 },
};

/** The country named by the server, or null before any was. */
let named: HomeCountry | null = null;

export function home(): HomeCountry {
  return named ?? UGANDA;
}

const isText = (value: unknown): value is string => typeof value === 'string' && value !== '';

/** A country as the server or this phone's storage gives it, or null when it is not whole. */
export function readCountry(value: unknown): HomeCountry | null {
  if (typeof value !== 'object' || value === null) return null;
  const { code, name, currency, timeZone, bounds } = value as Record<string, unknown>;
  if (!isText(code) || !/^[A-Z]{2}$/.test(code) || !isText(name) || !isText(currency) || !isText(timeZone) || typeof bounds !== 'object' || bounds === null) return null;
  const { minLat, maxLat, minLng, maxLng } = bounds as Record<string, unknown>;
  if (![minLat, maxLat, minLng, maxLng].every((n) => typeof n === 'number' && Number.isFinite(n))) return null;
  return { code, name, currency, timeZone, bounds: { minLat, maxLat, minLng, maxLng } as HomeCountry['bounds'] };
}

export async function setHome(country: HomeCountry | null): Promise<void> {
  named = country;
  await countryStore.save(country ? JSON.stringify(country) : null);
}

/** Reads the country kept with the saved sign-in, at launch. */
export async function loadHome(): Promise<void> {
  const kept = await countryStore.load();
  try {
    named = kept ? readCountry(JSON.parse(kept)) : null;
  } catch {
    named = null;
  }
}

/** Every call says which country it is for, read when it is made. */
export function toHome(fetchImpl: FetchLike): FetchLike {
  return (url, init) => fetchImpl(url, named ? { ...init, headers: { ...init.headers, 'X-Edify-Country': named.code } } : init);
}

/** The web app's address for the person's country (…/c/RW), for links out of the app. */
export function webAddress(site: string): string {
  return named ? `${site}/c/${named.code}` : site;
}

/**
 * Whose offline work this is on the phone. Uganda's keep the key they have
 * always had, so nothing already waiting on a phone is lost.
 */
export function offlineOwner(userId: string): string {
  return home().code === 'UG' ? userId : `${home().code}:${userId}`;
}

export type Found = { readonly kind: 'country'; readonly country: HomeCountry } | { readonly kind: 'alone' } | { readonly kind: 'refused'; readonly message: string; readonly isBusy: boolean };

/** Asks which country an email address belongs to. It throws when nothing answers. */
export async function findCountry(gatewayUrl: string, fetchImpl: FetchLike, email: string): Promise<Found> {
  const response = await fetchImpl(`${gatewayUrl}/door/find`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email: email.trim().toLowerCase() }),
  });
  if (response.status === 404 || response.status === 405) return { kind: 'alone' };
  const answer = (await response.json().catch(() => null)) as { country?: unknown; error?: unknown } | null;
  const country = response.ok ? readCountry(answer?.country) : null;
  if (country) return { kind: 'country', country };
  return { kind: 'refused', message: isText(answer?.error) ? answer.error : 'Edify cannot be reached just now. Try again in a moment.', isBusy: response.status === 429 };
}
