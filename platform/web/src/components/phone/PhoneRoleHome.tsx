/*
 * The Homes that are a page of their own (the Regional Program Lead's, the
 * Business Transformation Officer's and a lender's) on a phone, in the phone
 * Home the owner chose (HomeParts). Each reads the desktop page's own answer
 * (backend internal/programlead home.go, internal/lending officer.go and
 * pages.go): what needs the reader first, then its other blocks.
 */
import { Banknote, CalendarDays, CalendarPlus, ChartColumn, CircleAlert, ClipboardCheck, FileText, HandCoins, HeartHandshake, LayoutGrid, List, Plus, School, TrendingUp, Wallet, Zap } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

import type { PageAction, PageBlock } from '@/gen/edify/screens/v1/page_pb';
import type { GetPageResponse } from '@/gen/edify/screens/v1/page_screen_pb';
import { actionHref, resolveHref } from '@/lib/feedPage';
import { greetingAt, listRow, loanRow, needRow, shownFigures, tileOf } from '@/lib/phoneHome';
import type { RoleHome } from '@/lib/phoneHome';

import { HomeBand, HomeCard, HomeFigures, HomeNothing, HomeQuick, HomeRows } from './HomeParts';
import { PhoneBlocks } from './PhoneBlocks';

type Shortcut = { label: string; href: string; icon: LucideIcon };

const CALENDAR: Shortcut = { label: 'Calendar', href: '/calendar', icon: CalendarDays };

/** What each Home is called and leads to; the bottom bar's own tabs are not repeated. */
const HOMES: Readonly<Record<RoleHome, { role: string; figures: string; quick: readonly Shortcut[] }>> = {
  program: {
    role: 'Regional Program Lead',
    figures: 'The region this year',
    quick: [CALENDAR, { label: 'Programs', href: '/regional/program/oversight', icon: School }, { label: 'Reports', href: '/regional/program/reports', icon: FileText }],
  },
  officer: {
    role: 'Business Transformation Officer',
    figures: 'Loans today',
    quick: [CALENDAR, { label: 'Support cases', href: '/business-transformation', icon: HeartHandshake }, { label: 'School finances', href: '/business-transformation/business-accounting-finance', icon: Wallet }, { label: 'Report', href: '/business-transformation/quarterly-report', icon: FileText }],
  },
  lender: {
    role: 'Loan Partner',
    figures: 'Your loans today',
    quick: [CALENDAR],
  },
};

const FIGURE_ICONS: Readonly<Record<string, LucideIcon>> = {
  'Visits planned': CalendarDays,
  'Due work done': ClipboardCheck,
  'Core on pace': School,
  'SSA improved': ChartColumn,
  'Schools financed': School,
  'Principal left': Wallet,
  Overdue: CircleAlert,
  'Paid out': Banknote,
  'Use checked at the school': ClipboardCheck,
  'Active loans': HandCoins,
  'Still due this month': CalendarDays,
};

const ACTION_ICONS: Readonly<Record<string, LucideIcon>> = { Schedule: CalendarPlus, 'Add loan': Plus, 'Record repayment': Banknote };

/** The blocks a list's or table's rows come from. */
const isRows = (block: PageBlock) => block.kind.case === 'list' || block.kind.case === 'table';

export function PhoneRoleHome({ answer, home, first, pagePath, drawerHref }: { answer: GetPageResponse; home: RoleHome; first: string; pagePath: string; drawerHref: string }) {
  const resolve = (href: string) => resolveHref(pagePath, href);
  const hrefOf = (action: PageAction) => actionHref(action, pagePath, drawerHref);
  const { role, figures: title, quick } = HOMES[home];
  const blocks = answer.blocks;
  const strip = blocks.flatMap((block) => (block.kind.case === 'strip' ? [block.kind.value] : []))[0];
  const filters = blocks.flatMap((block) => (block.kind.case === 'filters' ? [block.kind.value] : []))[0];
  const year = filters?.filters.find((filter) => filter.name === 'fy');
  // A choice of one country is no choice: its figures are the page's.
  const choose = filters?.filters.some((filter) => filter.name === 'country' && filter.options.length > 2);
  const needs = blocks.find(isRows);
  const strips = blocks.findIndex((block) => block.kind.case === 'strip');
  // "See all 9 issues", between the issues and the figures.
  const allNeeds = blocks
    .slice(0, strips)
    .flatMap((block) => (block.kind.case === 'panel' ? block.kind.value.items : []))
    .flatMap((item) => (item.kind.case === 'links' ? item.kind.value.links : []))[0];
  const after = blocks.slice(strips + 1);
  const lists = after.filter((block) => block.kind.case === 'list' || (home === 'lender' && block.kind.case === 'table'));
  // One country alone would only repeat the figures above.
  const rest = after.filter((block) => !lists.includes(block) && (block.kind.case !== 'table' || home !== 'program' || block.kind.value.rows.length > 1));
  const actions = (answer.header?.actions ?? []).filter((action) => action.enabled).map((action) => ({ label: action.label, href: hrefOf(action), icon: ACTION_ICONS[action.label] ?? Plus }));
  const metrics = strip?.metrics ?? [];
  const wide = metrics.some((metric) => metric.value.length > 7);
  return (
    <div className="edify-home" data-page={pagePath} data-phone-home={home}>
      <HomeBand greeting={`${greetingAt(new Date())}${first ? `, ${first}` : ''}`} role={role} />
      <HomeFigures
        title={title}
        note={year?.options.find((option) => option.value === year.value)?.label ?? ''}
        wide={wide}
        figures={shownFigures(metrics, wide ? 6 : 4).map((metric) => ({ ...tileOf(metric), href: resolve(metric.href), icon: FIGURE_ICONS[metric.label] ?? TrendingUp }))}
      />
      {choose ? <Rest blocks={blocks.filter((block) => block.kind.case === 'filters')} pagePath={pagePath} drawerHref={drawerHref} /> : null}
      {needs ? <RowsCard id="ph-home-needs" name="Priority actions" icon={Zap} block={needs} home={home} resolve={resolve} hrefOf={hrefOf} more={allNeeds} /> : null}
      <HomeQuick items={[...actions, ...quick].slice(0, 4)} icon={LayoutGrid} />
      {lists.map((block, index) => (
        <RowsCard key={index} id={`ph-home-list-${index}`} name="" icon={home === 'program' ? CalendarDays : List} block={block} home={home} resolve={resolve} hrefOf={hrefOf} />
      ))}
      {rest.length ? <Rest blocks={rest} pagePath={pagePath} drawerHref={drawerHref} /> : null}
    </div>
  );
}

function Rest({ blocks, pagePath, drawerHref }: { blocks: PageBlock[]; pagePath: string; drawerHref: string }) {
  return (
    <div data-ph="page" data-home-rest="">
      <PhoneBlocks blocks={blocks} pagePath={pagePath} drawerHref={drawerHref} selectable={false} />
    </div>
  );
}

interface RowsCardProps {
  readonly id: string;
  /** The card's title, when not the block's own. */
  readonly name: string;
  readonly icon: LucideIcon;
  readonly block: PageBlock;
  readonly home: RoleHome;
  readonly resolve: (href: string) => string;
  readonly hrefOf: (action: PageAction) => string;
  readonly more?: { text: string; href: string } | undefined;
}

const ICONS: Readonly<Record<string, LucideIcon>> = { issue: CircleAlert, need: ClipboardCheck, loan: School };

function RowsCard({ id, name, icon, block, home, resolve, hrefOf, more }: RowsCardProps) {
  const { kind } = block;
  if (kind.case !== 'list' && kind.case !== 'table') return null;
  const link = more ?? (kind.case === 'table' ? kind.value.footerLink : undefined);
  const columns = kind.case === 'table' ? kind.value.columns.map((column) => column.label) : [];
  const rows =
    kind.case === 'list'
      ? kind.value.items.map((item) => listRow(item, resolve, hrefOf))
      : kind.value.rows.map((row) => (home === 'lender' && !name ? loanRow(row, columns, resolve) : needRow(row, resolve, hrefOf)));
  const empty = kind.case === 'list' ? kind.value.empty : kind.value.emptyMessage;
  return (
    <HomeCard id={id} title={name || kind.value.title} icon={icon} more={link ? { text: link.text.replace(/^See /, '').replace(/^all/, 'All'), href: resolve(link.href) } : undefined}>
      {rows.length ? <HomeRows rows={rows} iconOf={(row) => ICONS[row.kind] ?? ClipboardCheck} /> : <HomeNothing words={empty} />}
    </HomeCard>
  );
}
