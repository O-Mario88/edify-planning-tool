import { describe, expect, it } from 'vitest';

import { changePlace, countPlaces, newPlace, pathTo, placesOf, plural, withPlaces } from './places';

const levels = { region: 'Province', district: 'District', subCounty: 'Sector', parish: 'Cell' };
const place = (region: string, district: string, subCounty?: string, parish?: string) => ({ region, district, ...(subCounty ? { subCounty } : {}), ...(parish ? { parish } : {}) });

describe('places typed on the form', () => {
  it('become one line each, with empty boxes passed over', () => {
    const tree = [
      newPlace(' Kigali  City ', [newPlace('Gasabo', [newPlace('Remera', [newPlace('Rukiri I'), newPlace('')]), newPlace('Kacyiru')]), newPlace('')]),
      newPlace('Eastern', [newPlace('Kayonza')]),
      newPlace(''),
    ];
    expect(placesOf(tree, levels)).toEqual({
      places: [place('Kigali City', 'Gasabo', 'Remera', 'Rukiri I'), place('Kigali City', 'Gasabo', 'Kacyiru'), place('Eastern', 'Kayonza')],
    });
    expect(countPlaces(tree, levels)).toEqual([2, 2, 2, 1]);
  });

  it('say what is missing and where', () => {
    const problem = (tree: ReturnType<typeof newPlace>[]) => placesOf(tree, levels) as { id: number | null; problem: string };
    expect(problem([])).toEqual({ id: null, problem: 'Add at least one province and one district.' });
    const bare = newPlace('Eastern');
    expect(problem([bare])).toEqual({ id: bare.id, problem: 'Add at least one district in Eastern.' });
    const nameless = newPlace('', [newPlace('Gasabo')]);
    expect(problem([nameless])).toEqual({ id: nameless.id, problem: 'Enter the name of this province, or remove it.' });
    const again = newPlace('gasabo');
    expect(problem([newPlace('Kigali', [newPlace('Gasabo'), again])]).problem).toBe('gasabo is there twice. Remove one.');
    expect(problem([newPlace('Kigali', [newPlace('Gasabo')]), newPlace('Eastern', [again])])).toEqual({ id: again.id, problem: 'gasabo is in both Kigali and Eastern. Give each a different name.' });
  });

  it('leave out a level that has no name', () => {
    const tree = [newPlace('Copper', [newPlace('Kitwe', [newPlace('One')])])];
    expect(placesOf(tree, { ...levels, subCounty: '', parish: '' })).toEqual({ places: [place('Copper', 'Kitwe')] });
  });

  it('take in a file without losing or repeating what was typed', () => {
    const typed = [newPlace('Kigali City', [newPlace('Gasabo')]), newPlace('')];
    const tree = withPlaces(typed, [place('kigali city', 'Gasabo', 'Remera'), place('Eastern', 'Kayonza')]);
    expect(placesOf(tree, levels)).toEqual({ places: [place('Kigali City', 'Gasabo', 'Remera'), place('Eastern', 'Kayonza')] });
    expect(tree[0]!.id).toBe(typed[0]!.id);
    expect(placesOf(withPlaces(tree, [place('Eastern', 'Kayonza')]), levels)).toEqual(placesOf(tree, levels));
  });

  it('are changed, removed and found one at a time', () => {
    const cell = newPlace('Rukiri');
    const kept = newPlace('Eastern', [newPlace('Kayonza')]);
    const tree = [newPlace('Kigali', [newPlace('Gasabo', [cell])]), kept];
    const next = changePlace(tree, cell.id, (n) => ({ ...n, name: 'Remera' }));
    expect(next[0]!.under[0]!.under[0]!.name).toBe('Remera');
    expect(next[1]).toBe(kept);
    expect(changePlace(tree, kept.id, () => null)).toHaveLength(1);
    expect(changePlace(tree, -1, () => null)).toBe(tree);
    expect(pathTo(tree, cell.id)).toEqual([tree[0]!.id, tree[0]!.under[0]!.id, cell.id]);
  });

  it('read a long file quickly', () => {
    const many = Array.from({ length: 60_000 }, (_, i) => place(`R${i % 50}`, `D${i % 1000}-${i % 50}`, `S${i}`));
    const start = performance.now();
    expect(countPlaces(withPlaces([], many), levels)[2]).toBe(60_000);
    expect(performance.now() - start).toBeLessThan(3000);
  });

  it('are counted in ordinary words', () => {
    expect(['District', 'County', 'Traditional Authority', 'Woreda', 'Parish'].map(plural)).toEqual(['districts', 'counties', 'traditional authorities', 'woredas', 'parishes']);
  });
});
