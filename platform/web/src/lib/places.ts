/*
 * A new country's places as they are typed on the form: a region, the
 * districts under it, and so on down. The gateway is sent one line for each
 * place, as an uploaded file has (internal/countrybuild, CleanPlaces).
 */
import type { Levels, Place } from './onboarding';

export interface PlaceNode {
  readonly id: number;
  readonly name: string;
  readonly under: readonly PlaceNode[];
}

export type LevelKey = keyof Levels;
export const LEVEL_KEYS: readonly LevelKey[] = ['region', 'district', 'subCounty', 'parish'];

let last = 0;
export function newPlace(name = '', under: readonly PlaceNode[] = []): PlaceNode {
  last += 1;
  return { id: last, name, under };
}

const tidy = (name: string) => name.trim().replace(/\s+/g, ' ');

/** "district" → "districts", "County" → "counties", "Territory or city" → "territories or cities". */
export function plural(word: string): string {
  const w = word.trim().toLowerCase();
  if (w.includes(' or ')) return w.split(' or ').map(plural).join(' or ');
  if (/[^aeiou]y$/.test(w)) return `${w.slice(0, -1)}ies`;
  return /(s|x|ch|sh)$/.test(w) ? `${w}es` : `${w}s`;
}

/** The levels in use, from the largest: a level with no name ends them. */
export function levelsUsed(levels: Levels): string[] {
  const names = LEVEL_KEYS.map((key) => tidy(levels[key]));
  const end = names.findIndex((name) => name === '');
  return end < 0 ? names : names.slice(0, end);
}

/** The places of a file, added to the ones already there. */
export function withPlaces(tree: readonly PlaceNode[], places: readonly Place[]): PlaceNode[] {
  interface Growing { id: number; name: string; under: Growing[]; by: Map<string, Growing> }
  const grow = (nodes: readonly PlaceNode[]): { under: Growing[]; by: Map<string, Growing> } => {
    const under = nodes.map((n) => ({ id: n.id, name: n.name, ...grow(n.under) }));
    return { under, by: new Map(under.map((n) => [tidy(n.name).toLowerCase(), n])) };
  };
  const top = grow(tree.filter((n) => tidy(n.name) !== '' || n.under.length > 0));
  for (const place of places) {
    let at: { under: Growing[]; by: Map<string, Growing> } = top;
    for (const key of LEVEL_KEYS) {
      const name = tidy(place[key] ?? '');
      if (!name) break;
      let next = at.by.get(name.toLowerCase());
      if (!next) {
        next = { id: newPlace().id, name, under: [], by: new Map() };
        at.by.set(name.toLowerCase(), next);
        at.under.push(next);
      }
      at = next;
    }
  }
  const done = (nodes: Growing[]): PlaceNode[] => nodes.map((n) => ({ id: n.id, name: n.name, under: done(n.under) }));
  return done(top.under);
}

/** The tree with the place of that id changed, or taken out when change gives null. */
export function changePlace(tree: readonly PlaceNode[], id: number, change: (node: PlaceNode) => PlaceNode | null): readonly PlaceNode[] {
  let touched = false;
  const next = tree.flatMap((node) => {
    if (node.id === id) {
      touched = true;
      const changed = change(node);
      return changed ? [changed] : [];
    }
    const under = changePlace(node.under, id, change);
    if (under === node.under) return [node];
    touched = true;
    return [{ ...node, under }];
  });
  return touched ? next : tree;
}

/** How many places there are at each level in use. */
export function countPlaces(tree: readonly PlaceNode[], levels: Levels): number[] {
  const counts = levelsUsed(levels).map(() => 0);
  const walk = (nodes: readonly PlaceNode[], level: number) => {
    if (level >= counts.length) return;
    for (const node of nodes) {
      if (tidy(node.name)) counts[level]! += 1;
      walk(node.under, level + 1);
    }
  };
  walk(tree, 0);
  return counts;
}

/**
 * One line for each place, or what to correct and at which place. An empty
 * box with nothing under it is passed over.
 */
export function placesOf(tree: readonly PlaceNode[], levels: Levels): { places: Place[] } | { id: number | null; problem: string } {
  const words = levelsUsed(levels).map((w) => w.toLowerCase());
  const [region = 'region', district = 'district'] = words;
  const places: Place[] = [];
  const regionOf = new Map<string, string>();
  let wrong: { id: number; problem: string } | null = null;
  const walk = (nodes: readonly PlaceNode[], path: readonly string[]) => {
    const level = path.length;
    const seen = new Set<string>();
    for (const node of nodes) {
      if (wrong) return;
      const name = tidy(node.name);
      const under = level + 1 < words.length ? node.under.filter((n) => tidy(n.name) || n.under.length > 0) : [];
      if (!name) {
        if (under.length > 0) wrong = { id: node.id, problem: `Enter the name of this ${words[level]}, or remove it.` };
        continue;
      }
      if (seen.has(name.toLowerCase())) {
        wrong = { id: node.id, problem: `${name} is there twice. Remove one.` };
        return;
      }
      seen.add(name.toLowerCase());
      if (level === 0 && under.length === 0) {
        wrong = { id: node.id, problem: `Add at least one ${district} in ${name}.` };
        return;
      }
      if (level === 1) {
        const other = regionOf.get(name.toLowerCase());
        if (other !== undefined) {
          wrong = { id: node.id, problem: `${name} is in both ${other} and ${path[0]!}. Give each a different name.` };
          return;
        }
        regionOf.set(name.toLowerCase(), path[0]!);
      }
      const here = [...path, name];
      if (under.length > 0) walk(under, here);
      else places.push({ region: here[0]!, district: here[1]!, ...(here[2] ? { subCounty: here[2] } : {}), ...(here[3] ? { parish: here[3] } : {}) });
    }
  };
  walk(tree, []);
  if (wrong) return wrong;
  return places.length > 0 ? { places } : { id: null, problem: `Add at least one ${region} and one ${district}.` };
}

/** Where a place is, from the largest: the path to open to show it. */
export function pathTo(tree: readonly PlaceNode[], id: number): number[] {
  for (const node of tree) {
    if (node.id === id) return [id];
    const below = pathTo(node.under, id);
    if (below.length > 0) return [node.id, ...below];
  }
  return [];
}

