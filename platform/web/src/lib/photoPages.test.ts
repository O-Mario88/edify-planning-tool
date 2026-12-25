import { describe, expect, it } from 'vitest';

import { fitWithin, jpegName, needsRedraw, pagesValue } from './photoPages';
import type { FormPage } from './photoPages';

const page = (key: string, staged: string, error = ''): FormPage => ({ key, name: key, staged, error });

describe('the pages of a paper form', () => {
  it('redraws photos the gateway cannot join, and large ones', () => {
    expect(needsRedraw({ type: 'image/webp', size: 10, name: 'a.webp' })).toBe(true);
    expect(needsRedraw({ type: '', size: 10, name: 'IMG_1.HEIC' })).toBe(true);
    expect(needsRedraw({ type: 'image/jpeg', size: 3_000_000, name: 'a.jpg' })).toBe(true);
    expect(needsRedraw({ type: 'image/jpeg', size: 200_000, name: 'a.jpg' })).toBe(false);
    expect(needsRedraw({ type: 'application/pdf', size: 9_000_000, name: 'a.pdf' })).toBe(false);
  });

  it('keeps a photo within 2000 pixels and its shape', () => {
    expect(fitWithin(4000, 3000)).toEqual({ width: 2000, height: 1500 });
    expect(fitWithin(800, 600)).toEqual({ width: 800, height: 600 });
  });

  it('names a redrawn photo as the JPEG it is', () => {
    expect(jpegName('IMG 1.heic')).toBe('IMG 1.jpg');
    expect(jpegName('.webp')).toBe('photo.jpg');
  });

  it('sends the pages in order, leaves out a refused one, and waits for one still being sent', () => {
    expect(pagesValue([page('a', '1'), page('b', '', 'Too large'), page('c', '3')])).toBe('1,3');
    expect(pagesValue([page('a', '1'), page('b', '')])).toBe('');
    expect(pagesValue([])).toBe('');
  });
});
