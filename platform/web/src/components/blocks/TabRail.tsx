/*
 * A segmented tab rail: straight dividers, only the outer ends curved, the
 * selected segment filled and never a pill; 32px segments, never wrapping
 * (owner, 2026-09-26 and 2026-10-02). A long rail folds its
 * last tabs into More (RailMore).
 */
import Link from 'next/link';

import type { PageLinkTabs } from '@/gen/edify/screens/v1/page_pb';

import { RailMore } from './RailMore';

export function TabRail({ rail, counts }: { rail: PageLinkTabs; counts?: readonly (number | undefined)[] }) {
  return (
    <div className="flex min-w-0" data-block="tabs">
      <div role="tablist" aria-label={rail.label || undefined} className="inline-flex min-h-8 flex-nowrap items-stretch rounded-[8px] bg-[var(--edify-surface-muted)]">
        {rail.tabs.map((tab, index) => (
          <Link
            key={tab.href}
            href={tab.href}
            role="tab"
            aria-selected={tab.active}
            className={
              'relative flex h-8 items-center gap-2 whitespace-nowrap px-3.5 text-[length:var(--edify-text-label-size)] leading-none first:rounded-l-[8px] last:rounded-r-[8px] ' +
              (tab.active
                ? 'z-10 bg-[var(--edify-web-segment-active)] font-bold text-white'
                : 'font-semibold text-[var(--edify-text-muted)] hover:text-[var(--edify-text)]') +
              (index > 0 && !tab.active && !rail.tabs[index - 1]?.active
                ? ' before:absolute before:bottom-2 before:left-0 before:top-2 before:w-px before:bg-[var(--edify-border)]'
                : '')
            }
          >
            <span>{tab.label}</span>
            {counts?.[index] !== undefined ? (
              <>
                {' '}
                <span data-tab-count>{counts[index]}</span>
              </>
            ) : null}
          </Link>
        ))}
        <RailMore inTabs watch={rail.tabs.find((tab) => tab.active)?.href} />
      </div>
    </div>
  );
}
