'use client';

/*
 * The pages of the menu entry that is open, as tabs over each of them, so a
 * short menu still reaches every page. The tabs that do not fit fold into
 * More, as in the other rails. A menu without such entries draws nothing.
 */
import Link from 'next/link';
import { usePathname } from 'next/navigation';

import { RailMore } from '@/components/blocks/RailMore';
import type { NavSection } from '@/gen/edify/screens/v1/navigation_pb';
import { placesOf } from '@/lib/menu';

import { resolveActiveNavKey } from './Sidebar';

export function EntryTabs({ sections, path }: { sections: readonly NavSection[]; path: string }) {
  const here = usePathname() ?? path;
  const entries = sections.flatMap((section) => section.items).filter((item) => item.pages.length > 1);
  if (entries.length === 0) return null;
  const all = sections.flatMap((section) => section.items);
  const key = resolveActiveNavKey(
    all.flatMap((item) => placesOf(item).map((place) => ({ key: item.url, ...place }))),
    here,
  );
  const entry = entries.find((item) => item.url === key);
  if (!entry) return null;
  const open = resolveActiveNavKey(
    entry.pages.map((page) => ({ key: page.url, url: page.url, pageKey: page.pageKey })),
    here,
  );
  return (
    <nav aria-label={`${entry.label} pages`} className="edify-entry-tabs">
      <div className="edify-entry-tabs__rail">
        {entry.pages.map((page) => (
          <Link key={page.url} href={page.url} aria-current={page.url === open ? 'page' : undefined} className="edify-entry-tabs__tab">
            {page.label}
          </Link>
        ))}
        <RailMore watch={`${entry.url} ${open ?? ''}`} />
      </div>
    </nav>
  );
}
