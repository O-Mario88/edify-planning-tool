import { describe, expect, it } from 'vitest';

import { OFF_ROUTE_METERS, placeOnLine, progressOf } from './navigation';

// North 0.02° (2,226 m), then east 0.02° on the equator's scale, then back the same way.
const path = [{ lat: 0, lng: 32 }, { lat: 0.02, lng: 32 }, { lat: 0.02, lng: 32.02 }, { lat: 0.02, lng: 32 }, { lat: 0, lng: 32 }];
const side = 2226.4;
const legs = [[{ distance_meters: side }, { distance_meters: side }, { distance_meters: 0 }], [{ distance_meters: side }, { distance_meters: side }, { distance_meters: 0 }]];

describe('progressOf', () => {
  it('moves to the next turn as the person travels', () => {
    expect(progressOf(path, legs, { lat: 0, lng: 32 })).toMatchObject({ leg: 0, step: 0, metersToTurn: 0 });
    const onTheWay = progressOf(path, legs, { lat: 0.01, lng: 32 })!;
    expect(onTheWay).toMatchObject({ leg: 0, step: 1 });
    expect(Math.round(onTheWay.metersToTurn)).toBe(1113);
    expect(progressOf(path, legs, { lat: 0.02, lng: 32.01 })).toMatchObject({ leg: 0, step: 2 });
  });
  it('knows the way back from the way out on the same road', () => {
    let at = progressOf(path, legs, { lat: 0, lng: 32 })!;
    for (const p of [{ lat: 0.0199, lng: 32.012 }, { lat: 0.02, lng: 32.02 }, { lat: 0.02, lng: 32.012 }]) at = progressOf(path, legs, p, at)!;
    expect(at).toMatchObject({ leg: 1, step: 1 });
    expect(at.along).toBeGreaterThan(2 * side);
  });
  it('measures how far off the line a person is, between its points too', () => {
    expect(placeOnLine(path, { lat: 0.01, lng: 32.0005 }).off).toBeLessThan(OFF_ROUTE_METERS);
    expect(progressOf(path, legs, { lat: 0.01, lng: 31.99 })!.off).toBeGreaterThan(OFF_ROUTE_METERS);
  });
  it('gives nothing without a line or measured turns', () => {
    expect(progressOf([], legs, { lat: 0, lng: 32 })).toBeNull();
    expect(progressOf(path, [[]], { lat: 0, lng: 32 })).toBeNull();
  });
});
