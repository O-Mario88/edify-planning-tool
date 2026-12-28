/*
 * A menu of a few kinds of work: an entry of the menu may keep pages of its
 * own, which are tabs over each other rather than more lines in the menu
 * (owner, 2026-12-28, the Regional Program Lead's menu).
 */
import { create } from '@bufbuild/protobuf';

import { NavSectionSchema } from '@/gen/edify/screens/v1/navigation_pb';
import type { NavItem, NavSection } from '@/gen/edify/screens/v1/navigation_pb';

/** Every address an entry is the open one on: its own, its pages' and those it names besides. */
export function placesOf(item: NavItem): readonly { readonly url: string; readonly pageKey?: string }[] {
  return [{ url: item.url, pageKey: item.pageKey }, ...item.pages.map((page) => ({ url: page.url, pageKey: page.pageKey })), ...item.also.map((url) => ({ url }))];
}

/** Puts a page into the entry that keeps another one, after it; null when no entry does. */
export function besidePage(sections: readonly NavSection[], beside: string, page: NavItem): NavSection[] | null {
  if (!sections.some((section) => section.items.some((item) => item.pages.some((kept) => kept.url === beside)))) return null;
  return sections.map((section) => ({
    ...section,
    items: section.items.map((item) => {
      const at = item.pages.findIndex((kept) => kept.url === beside);
      return at < 0 ? item : { ...item, pages: [...item.pages.slice(0, at + 1), page, ...item.pages.slice(at + 1)] };
    }),
  }));
}

/**
 * The menu as the phone's More lists it: an entry with pages becomes a
 * section of them, and the pages about the reader come last.
 */
export function listed(sections: readonly NavSection[], account: readonly NavItem[]): NavSection[] {
  const out: NavSection[] = [];
  for (const section of sections) {
    const plain = section.items.filter((item) => item.pages.length < 2);
    if (plain.length > 0) out.push({ ...section, items: plain });
    for (const item of section.items) {
      if (item.pages.length > 1) out.push(create(NavSectionSchema, { label: item.label, items: item.pages }));
    }
  }
  return account.length > 0 ? [...out, create(NavSectionSchema, { label: 'About you', items: [...account] })] : out;
}
