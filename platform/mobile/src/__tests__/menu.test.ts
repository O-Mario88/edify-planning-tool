import { create } from '@bufbuild/protobuf';

import { NavItemSchema, NavSectionSchema } from '../gen/edify/screens/v1/navigation_pb';
import { entryOf, listed } from '../shell/menu';

const page = (label: string, url: string) => create(NavItemSchema, { label, url });
const home = create(NavItemSchema, { label: 'Home', url: '/dashboard', also: ['/home'] });
const work = create(NavItemSchema, { label: 'My Work', url: '/planning', pages: [page('Plan', '/planning'), page('Meetings', '/regional/meetings/')] });

describe('a short menu on the phone', () => {
  it('finds the entry a page belongs to', () => {
    expect(entryOf([home, work], '/regional/meetings/7?tab=x')?.label).toBe('My Work');
    expect(entryOf([home, work], '/home')?.label).toBe('Home');
    expect(entryOf([home, work], '/planning-monitor')).toBeNull();
  });

  it('lists every page of it under More', () => {
    const list = listed([create(NavSectionSchema, { items: [home, work] })], [page('My Budget', '/budget')]);
    expect(list.map((section) => [section.label, section.items.map((item) => item.label)])).toEqual([
      ['', ['Home']],
      ['My Work', ['Plan', 'Meetings']],
      ['About you', ['My Budget']],
    ]);
  });
});
