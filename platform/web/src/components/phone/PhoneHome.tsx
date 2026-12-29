/*
 * The Regional EdTech Lead's Home on a phone, in the phone Home the owner
 * chose (2026-12-26, "this is the mobile homepage I want", as /home draws
 * it): the greeting band, one card of four figures, the to-dos as rows to
 * tap, then what holds schools back, Quick access and the next dates. It
 * reads the same answer as the desktop's page (backend internal/edtech
 * home.go), whose lists are the tables of its "home-pair" group.
 */
import './phone.css';

import { CalendarDays, CalendarPlus, ChevronRight, ClipboardCheck, FilePen, FileText, GraduationCap, Handshake, LayoutGrid, MessageCircle, Monitor, School, ShieldCheck, TrendingUp, Wrench, Zap } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

import type { PageAction, PageBlock, PageLink, PageTable } from '@/gen/edify/screens/v1/page_pb';
import type { GetPageResponse } from '@/gen/edify/screens/v1/page_screen_pb';
import { actionHref, resolveHref } from '@/lib/feedPage';
import { firstName } from '@/lib/reader';
import { barOf, greetingAt, shortFigure, todoRow } from '@/lib/phoneHome';

import Link from '../page/FeedLink';
import { HomeBand, HomeCard, HomeFigures, HomeNothing, HomeQuick, HomeRows } from './HomeParts';
import { PhoneBlocks } from './PhoneBlocks';

const TODO_ICONS: Readonly<Record<string, LucideIcon>> = { report: FilePen, repair: Wrench, agreement: Handshake, follow: MessageCircle, other: ClipboardCheck };
const FIGURE_ICONS: readonly LucideIcon[] = [School, ShieldCheck, GraduationCap, Monitor];
/** Issues in view on a phone; the card's link has the rest. */
const ISSUES_SHOWN = 4;

const QUICK: readonly { label: string; href: string; icon: LucideIcon }[] = [
  { label: 'Calendar', href: '/calendar', icon: CalendarDays },
  { label: 'Partners', href: '/edtech/partners', icon: Handshake },
  { label: 'Reports', href: '/edtech/reports', icon: FileText },
];

const WEEKDAYS: Readonly<Record<string, string>> = { Mon: 'Monday', Tue: 'Tuesday', Wed: 'Wednesday', Thu: 'Thursday', Fri: 'Friday', Sat: 'Saturday', Sun: 'Sunday' };

const GLYPH = { className: 'edify-home-glyph', 'aria-hidden': true } as const;

const tables = (blocks: readonly PageBlock[]): PageTable[] => blocks.flatMap((block) => (block.kind.case === 'table' ? [block.kind.value] : []));

export async function PhoneHome({ answer, pagePath, drawerHref }: { answer: GetPageResponse; pagePath: string; drawerHref: string }) {
  const resolve = (href: string) => resolveHref(pagePath, href);
  const hrefOf = (action: PageAction) => actionHref(action, pagePath, drawerHref);
  const strip = answer.blocks.find((block) => block.kind.case === 'strip')?.kind;
  const figures = strip?.case === 'strip' ? strip.value.metrics.slice(0, 4) : [];
  const year = figures.map((figure) => /FY\d{4}/.exec(figure.helper)?.[0]).find(Boolean) ?? '';
  const [todos, dates, issues] = tables(answer.blocks);
  // One country alone would only repeat the figures above.
  const after = answer.blocks.slice(answer.blocks.findIndex((block) => block.kind.case === 'table' && block.kind.value === issues) + 1);
  const rest = after.filter((block) => block.kind.case !== 'table' || block.kind.value.rows.length > 1);
  // Schedule is the page's own button, which only who may plan is given.
  const schedule = answer.header?.actions.find((action) => action.enabled);
  const quick = [...(schedule ? [{ label: schedule.label, href: hrefOf(schedule), icon: CalendarPlus }] : []), ...QUICK];
  const name = await firstName();
  const more = (link?: PageLink) => (link?.href ? { text: link.text, href: resolve(link.href) } : undefined);
  return (
    <div className="edify-home" data-page={pagePath} data-phone-home="">
      <HomeBand greeting={`${greetingAt(new Date())}${name ? `, ${name}` : ''}`} role={['Regional EdTech Lead', answer.header?.eyebrow].filter(Boolean).join(' · ')} />
      <HomeFigures
        title="EdTech this year"
        note={year}
        figures={figures.map((figure, index) => ({ ...shortFigure(figure.label, figure.value), spoken: `${figure.label}: ${figure.value}. ${figure.helper}`, href: resolve(figure.href), icon: FIGURE_ICONS[index] ?? TrendingUp, tone: 'info' }))}
      />

      {todos ? (
        <HomeCard id="ph-home-todos" title="Your to-dos" icon={Zap} more={more(todos.footerLink)}>
          {todos.rows.length ? (
            <HomeRows rows={todos.rows.map((row) => todoRow(row, resolve))} iconOf={(row) => TODO_ICONS[row.kind] ?? ClipboardCheck} />
          ) : (
            <HomeNothing words={todos.emptyMessage} />
          )}
        </HomeCard>
      ) : null}

      {issues ? (
        <HomeCard id="ph-home-issues" title="What holds schools back" icon={TrendingUp} more={more(issues.footerLink)}>
          {issues.rows.length ? (
            <ul className="edify-home__list" role="list">
              {issues.rows.slice(0, ISSUES_SHOWN).map((row) => {
                const [what, schools] = row.cells;
                const action = row.cells.flatMap((cell) => cell.actions)[0];
                return (
                  <li key={what?.text}>
                    <Link href={action ? hrefOf(action) : resolve(what?.href ?? '')} className="edify-home__item">
                      <span className="edify-home__item-body">
                        <span className="edify-home__item-name">{what?.text}</span>
                        {schools?.fraction !== undefined ? (
                          <span data-home-bar="" aria-hidden="true">
                            <span style={{ width: barOf(schools.fraction) }} />
                          </span>
                        ) : null}
                        <span className="edify-home__item-sub">{schools?.text}</span>
                      </span>
                      <span className="edify-home__item-go">
                        {action?.label ?? 'Open'}
                        <ChevronRight {...GLYPH} />
                      </span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          ) : (
            <HomeNothing words={issues.emptyMessage} />
          )}
        </HomeCard>
      ) : null}

      <HomeQuick items={quick} icon={LayoutGrid} />

      {dates ? (
        <HomeCard id="ph-home-dates" title="Your next dates" icon={CalendarDays} more={more(dates.footerLink)}>
          {dates.rows.length ? (
            <ul className="edify-home__list" role="list">
              {dates.rows.map((row) => {
                const [what, when] = row.cells;
                // "Thu 7 Jan" or, with a time, "7 Jan, 15:04".
                const [, weekday = '', day = '', month = '', time = ''] = /^(?:(\w{3}) )?(\d+) (\w{3})(?:, (.+))?$/.exec(when?.text ?? '') ?? [];
                return (
                  <li key={`${what?.text}${when?.text}`}>
                    <Link href={resolve(what?.href ?? '')} className="edify-home__item edify-home__item--upcoming">
                      <span className="edify-home__datebox">
                        <span>{month.toUpperCase()}</span>
                        <strong>{day}</strong>
                      </span>
                      <span className="edify-home__item-body">
                        <span className="edify-home__item-name">{what?.text}</span>
                        {weekday || time ? <span className="edify-home__item-sub">{[WEEKDAYS[weekday], time].filter(Boolean).join(', ')}</span> : null}
                      </span>
                      <span className="edify-home__item-go edify-home__item-go--quiet">
                        <ChevronRight {...GLYPH} />
                      </span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          ) : (
            <HomeNothing words={dates.emptyMessage} />
          )}
        </HomeCard>
      ) : null}

      {rest.length ? (
        <div data-ph="page" data-home-rest="">
          <PhoneBlocks blocks={rest} pagePath={pagePath} drawerHref={drawerHref} selectable={false} />
        </div>
      ) : null}
    </div>
  );
}
