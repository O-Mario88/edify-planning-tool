/** A list with nothing in it says so. */
import { create } from '@bufbuild/protobuf';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import { PageListSchema } from '@/gen/edify/screens/v1/page_pb';

import { FeedList } from './FeedList';

const drawn = (list: Parameters<typeof create<typeof PageListSchema>>[1]) => renderToStaticMarkup(<FeedList list={create(PageListSchema, list)} resolve={(href) => href} hrefOf={() => ''} />);

describe('a list', () => {
  it('says that it is empty, and only then', () => {
    expect(drawn({ title: 'My day', empty: 'Nothing is planned for today.' })).toContain('Nothing is planned for today.');
    expect(drawn({ title: 'My day', empty: 'Nothing is planned for today.', items: [{ title: 'Call' }] })).not.toContain('Nothing is planned');
  });
});
