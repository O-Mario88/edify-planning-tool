/** A menu of a few entries: one line is marked on every page under it, and the pages are tabs. */
import { create } from '@bufbuild/protobuf';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';

import { NavItemSchema, NavSectionSchema } from '@/gen/edify/screens/v1/navigation_pb';
import { besidePage, listed } from '@/lib/menu';

import { EntryTabs } from './EntryTabs';
import { SidebarNav } from './Sidebar';

const path = vi.fn<() => string>();
vi.mock('next/navigation', () => ({ usePathname: () => path() }));

const item = (label: string, url: string, pages: readonly (readonly [string, string])[] = [], also: string[] = []) =>
  create(NavItemSchema, { label, url, also, pages: pages.map(([name, at]) => create(NavItemSchema, { label: name, url: at })) });
const MENU = [
  create(NavSectionSchema, {
    items: [
      item('Home', '/dashboard', [], ['/home', '/regional/program/issues']),
      item('My Work', '/planning', [['Plan', '/planning'], ['Meetings', '/regional/meetings'], ['To-Do', '/todos']]),
      item('Countries', '/regional/program/countries', [['Overview', '/regional/program/countries'], ['Map', '/country-map/']], ['/regional/program/figures']),
    ],
  }),
];

function at(here: string) {
  path.mockReturnValue(here);
  const marked = (html: string) => [...html.matchAll(/<a\b[^>]*aria-current="page"[^>]*>/g)].map((m) => /href="([^"]*)"/.exec(m[0])?.[1]);
  return { menu: marked(renderToStaticMarkup(<SidebarNav sections={MENU} path={here} />)), tabs: renderToStaticMarkup(<EntryTabs sections={MENU} path={here} />), open: marked(renderToStaticMarkup(<EntryTabs sections={MENU} path={here} />)) };
}

describe('the entries of a short menu', () => {
  it('marks one entry and one tab on a page under it', () => {
    expect(at('/regional/meetings/7')).toMatchObject({ menu: ['/planning'], open: ['/regional/meetings'] });
    expect(at('/todos')).toMatchObject({ menu: ['/planning'], open: ['/todos'] });
    expect(at('/country-map')).toMatchObject({ menu: ['/regional/program/countries'], open: ['/country-map'] });
  });

  it('keeps the entry on a page that has no tab, and draws no tabs for one page or none', () => {
    expect(at('/regional/program/figures/planning')).toMatchObject({ menu: ['/regional/program/countries'], open: [] });
    expect(at('/home')).toMatchObject({ menu: ['/dashboard'], tabs: '' });
    expect(at('/notifications')).toMatchObject({ menu: [], tabs: '' });
  });

  it('is never read as a list of pages to turn, which the stylesheet squeezes', () => {
    expect(/aria-label="([^"]*)"/.exec(at('/planning').tabs)?.[1]).not.toMatch(/page/i);
  });

  it('is listed whole on the phone, the reader’s own pages last', () => {
    const list = listed(MENU, [item('My Budget', '/budget')]);
    expect(list.map((section) => [section.label, section.items.length])).toEqual([['', 1], ['My Work', 3], ['Countries', 2], ['About you', 1]]);
    expect(besidePage(MENU, '/country-map/', item('Country Totals', '/country-totals'))?.[0]?.items[2]?.pages.map((page) => page.label)).toEqual(['Overview', 'Map', 'Country Totals']);
    expect(besidePage(MENU, '/schools', item('x', '/x'))).toBeNull();
  });
});
