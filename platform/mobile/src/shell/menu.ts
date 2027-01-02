/*
 * A menu of a few kinds of work (the web's lib/menu.ts): an entry may keep
 * pages of its own. The app shows them as tabs over each other, and More
 * lists each entry's pages as a section, the reader's own pages last.
 */
import { create } from '@bufbuild/protobuf';

import { NavSectionSchema } from '../gen/edify/screens/v1/navigation_pb';
import type { NavItem, NavSection } from '../gen/edify/screens/v1/navigation_pb';

function pathOf(url: string): string {
  return url.split(/[?#]/)[0].replace(/\/+$/, '') || '/';
}

/** The entry a path belongs to: the one with the longest address over it. */
export function entryOf(items: readonly NavItem[], path: string): NavItem | null {
  const here = pathOf(path);
  let best: NavItem | null = null;
  let length = 0;
  for (const item of items) {
    for (const url of [item.url, ...item.pages.map((page) => page.url), ...item.also]) {
      const at = pathOf(url);
      if ((here === at || here.startsWith(`${at}/`)) && at.length > length) {
        best = item;
        length = at.length;
      }
    }
  }
  return best;
}

export function listed(sections: readonly NavSection[], account: readonly NavItem[]): NavSection[] {
  const out: NavSection[] = [];
  for (const section of sections) {
    const plain = section.items.filter((item) => item.pages.length < 2);
    if (plain.length > 0) out.push(create(NavSectionSchema, { label: section.label, items: plain }));
    for (const item of section.items) {
      if (item.pages.length > 1) out.push(create(NavSectionSchema, { label: item.label, items: item.pages }));
    }
  }
  return account.length > 0 ? [...out, create(NavSectionSchema, { label: 'About you', items: [...account] })] : out;
}
