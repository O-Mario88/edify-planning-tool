import { describe, expect, it } from 'vitest';

import FeedLink from './FeedLink';

describe('a feed link', () => {
  const kind = (href: string) => FeedLink({ href, children: 'Open' }).type;
  it('leaves forms and files to the browser, and opens pages in place', () => {
    expect(kind('/dashboard#drawer=%2Fx%2Fnew')).toBe('a');
    expect(kind('/planning')).not.toBe('a');
  });
});
