import { describe, expect, it } from 'vitest';

import { figureLine, isFigure } from './figureLine';

const figures = (text: string) => figureLine(text)?.map((fact) => fact.filter((part) => part.figure).map((part) => part.text).join());

describe('figureLine', () => {
  it('takes figures joined by dots apart, each figure on its own', () => {
    expect(figures('704 schools · 182 planned · 522 not planned · UGX 62,000')).toEqual(['704', '182', '522', 'UGX 62,000']);
    expect(figures('0 / 560 · 0% · 560 left')).toEqual(['0,560', '0%', '560']);
  });

  it('does not count the number in a name', () => {
    expect(figures('Program Lead 1 · 6 staff · 704 schools')).toEqual(['', '6', '704']);
  });

  it('leaves prose, short lines and lists of words as they are', () => {
    expect(figureLine('24 staff · 0 partner')).toBeNull();
    expect(figureLine('Mukono · Central · Core')).toBeNull();
    expect(figureLine('Every staff member’s planned costs, for the whole country · Week 53 · FY 2027')).toBeNull();
  });
});

describe('isFigure', () => {
  it('is one figure, with its currency or its percent, and nothing else', () => {
    for (const caption of ['150', 'UGX 62,000', '19.5%', '16.98M']) expect(isFigure(caption)).toBe(true);
    for (const caption of ['30 · Capacity Review', 'Knowledge & compliance', '']) expect(isFigure(caption)).toBe(false);
  });
});
