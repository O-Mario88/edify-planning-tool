/*
 * The ready-made lists of places, made by scripts/build_country_places.py.
 * Choosing one of these countries fills in what its levels are called and
 * every place, all of it open to change before the country is added.
 */
import type { Place } from './onboarding';

type Under = readonly string[] | { readonly [name: string]: Under };

export interface PlaceList {
  readonly levels: readonly string[];
  readonly source: string;
  /** The year the list describes. */
  readonly asOf: string;
  readonly note: string;
  readonly places: Under;
}

const LISTS: Readonly<Record<string, () => Promise<{ default: unknown }>>> = {
  BI: () => import('@/data/places/BI.json'),
  CD: () => import('@/data/places/CD.json'),
  DJ: () => import('@/data/places/DJ.json'),
  ER: () => import('@/data/places/ER.json'),
  ET: () => import('@/data/places/ET.json'),
  KE: () => import('@/data/places/KE.json'),
  RW: () => import('@/data/places/RW.json'),
  SO: () => import('@/data/places/SO.json'),
  SS: () => import('@/data/places/SS.json'),
  TZ: () => import('@/data/places/TZ.json'),
};

export const LISTED: readonly string[] = Object.keys(LISTS);

/** The country's list, or null when there is none and its places are typed. */
export async function placeList(code: string): Promise<PlaceList | null> {
  const load = LISTS[code];
  return load ? ((await load()).default as PlaceList) : null;
}

/** One line for each place at the lowest level. */
export function linesOf(list: PlaceList): Place[] {
  const out: Place[] = [];
  const walk = (under: Under, path: readonly string[]) => {
    if (Array.isArray(under)) {
      for (const name of under as readonly string[]) {
        const [region = '', district = '', subCounty, parish] = [...path, name];
        out.push({ region, district, ...(subCounty ? { subCounty } : {}), ...(parish ? { parish } : {}) });
      }
      return;
    }
    for (const [name, below] of Object.entries(under)) walk(below, [...path, name]);
  };
  walk(list.places, []);
  return out;
}
