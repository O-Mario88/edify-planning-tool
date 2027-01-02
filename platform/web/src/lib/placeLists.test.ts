import { describe, expect, it } from 'vitest';

import FACTS from './countryFacts.json';
import { formFor } from './onboarding';
import type { CountryFact } from './onboarding';
import { LISTED, linesOf, placeList } from './placeLists';
import { countPlaces, placesOf, withPlaces } from './places';

const facts = FACTS as unknown as CountryFact[];

// The published number at each level. Rwanda’s source draws one of its 2,148 cells twice.
const COUNTS: Record<string, number[]> = {
  BI: [5, 42, 451, 3046], CD: [26, 165, 0, 0], DJ: [6, 23], ER: [6, 58], ET: [14, 104, 1129, 0],
  KE: [8, 47, 290, 1450], RW: [5, 30, 416, 2147], SO: [18, 90], SS: [11, 79, 512, 0], TZ: [31, 170, 3643, 0],
};

describe('the ready-made places', () => {
  it('cover East Africa outside Uganda', () => {
    expect([...LISTED].sort()).toEqual(Object.keys(COUNTS).sort());
  });

  it.each(LISTED)('of %s are complete and pass the form’s own checks', async (code) => {
    const list = (await placeList(code))!;
    const form = formFor(facts.find((f) => f.code === code)!, { adminName: '', adminEmail: '', place: '' });
    expect(Object.values(form.levels)).toEqual(list.levels);
    const lines = linesOf(list);
    const tree = withPlaces([], lines);
    expect(countPlaces(tree, form.levels)).toEqual(COUNTS[code]);
    expect(placesOf(tree, form.levels)).toEqual({ places: lines });
    expect(list.source).not.toBe('');
    expect(list.asOf).toMatch(/^20\d\d$/);
    for (const line of lines) {
      for (const name of Object.values(line)) expect(name, name).toMatch(/^[\p{L}\d][\p{L}\d .,'’()/-]*$/u);
    }
  });

  it('put known places where they belong', async () => {
    const has = async (code: string, ...path: string[]) => linesOf((await placeList(code))!).some((l) => Object.values(l).join('/') === path.join('/'));
    expect(await has('KE', 'Nairobi', 'Nairobi', 'Ruaraka', 'Mathare North')).toBe(true);
    expect(await has('KE', 'Rift Valley', 'Laikipia', 'Laikipia East', 'Umande')).toBe(true);
    expect(await has('RW', 'City of Kigali', 'Gasabo', 'Remera', 'Rukiri I')).toBe(true);
    expect(await has('CD', 'Nord-Kivu', 'Goma')).toBe(true);
  });

  it('are typed where there is no list', async () => {
    expect(await placeList('GH')).toBeNull();
  });
});
