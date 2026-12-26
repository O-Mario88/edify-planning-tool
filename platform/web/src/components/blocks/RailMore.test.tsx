import { expect, test } from 'vitest';

import { fitting } from './RailMore';

test('every tab stays while they all fit', () => {
  expect(fitting([50, 50, 50], 0, 150)).toEqual([true, true, true]);
});

test('once a tab does not fit, the later ones fold too, so the order is kept', () => {
  expect(fitting([50, 120, 20], 0, 100)).toEqual([true, false, false]);
});

test('the chosen tab stays wherever it is', () => {
  expect(fitting([50, 50, 50, 60], 3, 120)).toEqual([true, false, false, true]);
});
