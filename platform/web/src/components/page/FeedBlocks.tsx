/*
 * A page's blocks in the order the page draws them (PageBlock). The kinds
 * Planning, My Plan, Clusters and the school profile answer with are drawn;
 * any other kind the gateway may add later is named as not drawn yet rather
 * than silently dropped.
 */
import { Inbox } from 'lucide-react';
import type { ReactNode } from 'react';
import type { PageAction, PageBlock, PageLinkTabs } from '@/gen/edify/screens/v1/page_pb';
import { actionHref, resolveHref } from '@/lib/feedPage';
import { liftHeroes } from '@/lib/heroStrip';
import { presentBlocks, tabCount } from '@/lib/presentBlocks';
import { headingOnly, tableNote } from '@/lib/tableNote';

import { BUTTON_PRIMARY } from '../blocks/buttons';
import { FilterBar } from '../blocks/FilterBar';
import { Pager } from '../blocks/Pager';
import { TabRail } from '../blocks/TabRail';
import { Icon } from '../shell/icons';
import { Explanation } from './Explanation';
import { FeedChart } from './FeedChart';
import { FeedChips } from './FeedChips';
import { FeedFacts } from './FeedFacts';
import { FeedForm, FeedList } from './FeedList';
import { FeedMarkup } from './FeedMarkup';
import { FeedPanel } from './FeedPanel';
import { FeedRail } from './FeedRail';
import { FeedReader } from './FeedReader';
import { FeedRecord } from './FeedRecord';
import { FeedSegments } from './FeedSegments';
import { FeedStrip } from './FeedStrip';
import { FeedTable } from './FeedTable';

export interface FeedBlocksProps {
  readonly blocks: readonly PageBlock[];
  readonly pagePath: string;
  readonly drawerHref: string;
  readonly selectable: boolean;
  /** The filter row ends in a × back to the bare page; the school profile has no Clear. */
  readonly clearFilters?: boolean;
}

function LinkTabsBlock({ rail, pagePath, hrefOf }: { rail: PageLinkTabs; pagePath: string; hrefOf: (action: PageAction) => string }) {
  // A count at a label's end ("My activities 8") is drawn as the tab's badge.
  const counted = rail.tabs.map((tab) => tabCount(tab.label));
  const resolved = { ...rail, tabs: rail.tabs.map((tab, index) => ({ ...tab, label: counted[index]?.label ?? tab.label, href: resolveHref(pagePath, tab.href) })) };
  const beside = rail.beside;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <TabRail rail={resolved} counts={counted.map((c) => c.count || undefined)} />
      {beside ? (
        <a href={hrefOf(beside)} className={BUTTON_PRIMARY} data-action={beside.key}>
          <Icon name="calendar" className="h-[18px] w-[18px]" />
          <span>{beside.label}</span>
        </a>
      ) : null}
    </div>
  );
}

/** A pager strip that follows a table or a list's empty state is that card's foot, as on the page. */
function joinsPrevious(blocks: readonly PageBlock[], index: number): boolean {
  const before = blocks[index - 1]?.kind.case;
  return blocks[index]?.kind.case === 'pager' && (before === 'table' || before === 'panel');
}

/**
 * The blocks in order, each run of blocks naming the same group (the Admin
 * dashboard's cards in admin-ops-grid) wrapped in that existing layout, so
 * its stylesheet sets them side by side as on the existing page.
 */
export function inGroups(blocks: readonly PageBlock[], draw: (block: PageBlock, index: number) => ReactNode): ReactNode[] {
  const out: ReactNode[] = [];
  for (let index = 0; index < blocks.length; ) {
    const group = blocks[index]?.group ?? '';
    if (!group) {
      out.push(draw(blocks[index] as PageBlock, index));
      index += 1;
      continue;
    }
    const run: ReactNode[] = [];
    let end = index;
    while (end < blocks.length && blocks[end]?.group === group) {
      run.push(draw(blocks[end] as PageBlock, end));
      end += 1;
    }
    out.push(
      <div key={`group-${index}`} className={group} data-group={group}>
        {run}
      </div>,
    );
    index = end;
  }
  return out;
}

export function FeedBlocks({ blocks: given, pagePath, drawerHref, selectable, clearFilters = true }: FeedBlocksProps) {
  // The page's hero figures lead it, larger (lib/heroStrip, owner 2026-11-20).
  // Counted links read as figure tiles (lib/presentBlocks, owner 2026-11-20).
  const { blocks, heroAt } = liftHeroes(presentBlocks(given), pagePath);
  const resolve = (href: string) => resolveHref(pagePath, href);
  const hrefOf = (action: PageAction) => actionHref(action, pagePath, drawerHref);
  const pagerOf = (block: PageBlock | undefined) =>
    block?.kind.case === 'pager' ? <Pager pager={{ ...block.kind.value, pages: block.kind.value.pages.map((page) => ({ ...page, href: resolve(page.href) })) }} /> : undefined;
  const draw = (block: PageBlock, index: number) => {
        const kind = block.kind;
        if (joinsPrevious(blocks, index)) return null;
        const footer = joinsPrevious(blocks, index + 1) ? pagerOf(blocks[index + 1]) : undefined;
        switch (kind.case) {
          case 'filters':
            return (
              <FilterBar
                key={index}
                action={pagePath}
                clearHref={clearFilters ? pagePath : undefined}
                oneRow
                hidden={kind.value.hidden}
                filters={kind.value.filters.map((filter) => ({
                  name: filter.name,
                  label: filter.label,
                  caption: filter.caption,
                  more: filter.more,
                  value: filter.value,
                  options: filter.options.map(({ value, label }) => ({ value, label })),
                }))}
              />
            );
          case 'strip':
            return <FeedStrip key={index} strip={kind.value} resolve={resolve} hero={index === heroAt} pagePath={pagePath} />;
          case 'panel': {
            const heading = headingOnly(block);
            if (heading) {
              return (
                <div key={index} className="pt-2" data-block="heading">
                  <h2 className="text-[length:var(--edify-text-title-size)] font-bold">{heading.title}</h2>
                  {heading.subtitle ? <p className="edify-text-caption edify-text-muted">{heading.subtitle}</p> : null}
                </div>
              );
            }
            const note = tableNote(blocks, index);
            if (note) {
              return (
                <section key={index} className="card p-0 overflow-hidden" data-block="note">
                  <Explanation text={note} bare />
                </section>
              );
            }
            return <FeedPanel key={index} panel={kind.value} resolve={resolve} drawerHref={drawerHref} footer={footer} />;
          }
          case 'linkTabs':
            return <LinkTabsBlock key={index} rail={kind.value} pagePath={pagePath} hrefOf={hrefOf} />;
          case 'table':
            return <FeedTable key={index} table={kind.value} pagePath={pagePath} drawerHref={drawerHref} selectable={selectable} footer={footer} />;
          case 'record':
            return <FeedRecord key={index} record={kind.value} pagePath={pagePath} drawerHref={drawerHref} />;
          case 'pager':
            return (
              <div key={index} className="overflow-hidden card">
                {pagerOf(block)}
              </div>
            );
          case 'section':
            return <h2 key={index} className="pt-2 text-[length:var(--edify-text-title-size)] font-bold">{kind.value}</h2>;
          case 'facts':
            return <FeedFacts key={index} facts={kind.value} resolve={resolve} />;
          case 'rail':
            return <FeedRail key={index} rail={kind.value} resolve={resolve} />;
          case 'chart':
            return <FeedChart key={index} chart={kind.value} />;
          case 'segments':
            return (
              <FeedSegments
                key={index}
                title={kind.value.title}
                subtitle={kind.value.subtitle}
                caption={kind.value.caption}
                segments={kind.value.segments.map((segment) => ({
                  label: segment.label,
                  count: segment.count,
                  active: segment.active,
                  body: <FeedBlocks blocks={segment.blocks} pagePath={pagePath} drawerHref={drawerHref} selectable={selectable} />,
                }))}
              />
            );
          case 'markup':
            return <FeedMarkup key={index} markup={kind.value} />;
          case 'reader':
            return <FeedReader key={kind.value.versionId} reader={kind.value} />;
          case 'list':
            return <FeedList key={index} list={kind.value} resolve={resolve} hrefOf={hrefOf} />;
          case 'chips':
            return <FeedChips key={index} chips={kind.value} />;
          case 'form':
            return <FeedForm key={index} form={kind.value} drawerHref={drawerHref} pagePath={pagePath} />;
          case 'empty':
            // An empty state is a quiet card with its mark, as on the phone, not loose text under the last card.
            return (
              <div key={index} data-block="empty" className="card flex items-center justify-center gap-2 px-4 py-5 text-[length:var(--edify-text-label-size)] font-medium text-[var(--edify-text-muted)]">
                <Inbox className="h-[18px] w-[18px] shrink-0" aria-hidden="true" />
                <span>{kind.value}</span>
              </div>
            );
          case 'scopeLine':
            return <p key={index} className="text-[length:var(--edify-text-label-size)] font-medium text-[var(--edify-text-muted)]">{kind.value}</p>;
          case undefined:
            return null;
          default:
            return (
              <p key={index} data-block="not-drawn" className="rounded-[10px] border border-dashed border-[var(--edify-border)] px-4 py-3 text-[var(--edify-text-muted)]">
                This part of the page is not drawn here yet.
              </p>
            );
        }
  };
  return <>{inGroups(blocks, draw)}</>;
}
