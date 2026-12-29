/*
 * The Regional EdTech Lead's Home on a phone, in the phone Home the owner
 * chose (2026-12-26, "this is the mobile homepage I want", as /home draws
 * it): the greeting band, one card of four figures, the to-dos as rows to
 * tap, then what holds schools back, Quick access and the next dates. It
 * reads the same answer as the desktop's page (backend internal/edtech
 * home.go), whose lists are the tables of its "home-pair" group.
 */
import './phone.css';

import { ArrowRight, CalendarDays, CalendarPlus, ChevronRight, ClipboardCheck, Clock, FilePen, FileText, GraduationCap, Handshake, LayoutGrid, MessageCircle, Monitor, School, ShieldCheck, TrendingUp, Wrench, Zap } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';

import { IdentityService } from '@/gen/edify/identity/v1/identity_pb';
import type { PageAction, PageBlock, PageLink, PageTable } from '@/gen/edify/screens/v1/page_pb';
import type { GetPageResponse } from '@/gen/edify/screens/v1/page_screen_pb';
import { asReader } from '@/lib/auth';
import { actionHref, resolveHref } from '@/lib/feedPage';
import { gatewayClient } from '@/lib/gateway';
import { barOf, greetingAt, kindOf, shortFigure, splitTodo } from '@/lib/phoneHome';

import Link from '../page/FeedLink';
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

function Card({ id, title, icon: Icon, more, resolve, children }: { id: string; title: string; icon: LucideIcon; more?: PageLink; resolve: (href: string) => string; children: ReactNode }) {
  return (
    <section className="edify-home__card" aria-labelledby={id}>
      <div className="edify-home__card-head">
        <h2 id={id} className="edify-home__card-title">
          <span className="edify-home__head-glyph">
            <Icon {...GLYPH} />
          </span>
          {title}
        </h2>
        {more?.href ? (
          <Link href={resolve(more.href)} className="edify-home__see-all">
            {more.text}
            <ArrowRight {...GLYPH} />
          </Link>
        ) : null}
      </div>
      {children}
    </section>
  );
}

function Nothing({ words }: { words: string }) {
  return (
    <div className="edify-home__empty">
      <p className="edify-home__empty-copy">{words}</p>
    </div>
  );
}

const tables = (blocks: readonly PageBlock[]): PageTable[] => blocks.flatMap((block) => (block.kind.case === 'table' ? [block.kind.value] : []));

async function firstName(): Promise<string> {
  const { session } = await asReader((token) => gatewayClient(IdentityService, token).getSession({}));
  return session?.name.trim().split(/\s+/)[0] ?? '';
}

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
  return (
    <div className="edify-home" data-page={pagePath} data-phone-home="">
      <header className="edify-home__hero edify-inverse-surface">
        <h1 className="edify-page-title edify-home__greeting">
          <span className="edify-home__greeting-words">
            {greetingAt(new Date())}
            {name ? `, ${name}` : ''}
          </span>
        </h1>
        <p className="edify-home__subtitle">Here’s what needs you today</p>
        <p className="edify-home__role">Regional EdTech Lead{answer.header?.eyebrow ? ` · ${answer.header.eyebrow}` : ''}</p>
      </header>

      <section className="edify-home__card edify-home__overview" aria-labelledby="ph-home-figures">
        <div className="edify-home__card-head">
          <h2 id="ph-home-figures" className="edify-home__card-title">
            EdTech this year
          </h2>
          <span className="edify-home__date">{year}</span>
        </div>
        <ul className="edify-home__figures" role="list" data-count={figures.length}>
          {figures.map((figure, index) => {
            const Icon = FIGURE_ICONS[index] ?? TrendingUp;
            const short = shortFigure(figure.label, figure.value);
            return (
              <li key={figure.label}>
                <Link href={resolve(figure.href)} className="edify-home__figure edify-home__figure--info">
                  <Icon {...GLYPH} style={{ color: 'var(--tone-ink)' }} />
                  <span className="edify-home__figure-value" aria-hidden="true">
                    {short.value}
                  </span>
                  <span className="edify-home__figure-label" aria-hidden="true">
                    {short.label}
                  </span>
                  <span className="sr-only">
                    {figure.label}: {figure.value}. {figure.helper}
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      </section>

      {todos ? (
        <Card id="ph-home-todos" title="Your to-dos" icon={Zap} more={todos.footerLink} resolve={resolve}>
          {todos.rows.length ? (
            <ul className="edify-home__list" role="list">
              {todos.rows.map((row) => {
                const [what, by] = row.cells;
                const { title, detail } = splitTodo(what?.text ?? '');
                const { kind, verb } = kindOf(title);
                const Icon = TODO_ICONS[kind] ?? ClipboardCheck;
                const tone = by?.tone === 'danger' ? 'alert' : by?.tone === 'warning' ? 'caution' : 'info';
                return (
                  <li key={what?.text}>
                    <Link href={resolve(what?.href ?? '')} className="edify-home__item">
                      <span className={`edify-home__item-mark edify-home__item-mark--${tone}`}>
                        <Icon {...GLYPH} />
                      </span>
                      <span className="edify-home__item-body">
                        <span className="edify-home__item-name">{title}</span>
                        {detail ? <span className="edify-home__item-sub">{detail}</span> : null}
                        {by && by.text !== 'No date' ? (
                          <span className="edify-home__item-tags">
                            <span className={`edify-home__due edify-home__due--${tone}`}>
                              <Clock {...GLYPH} />
                              {tone === 'alert' ? 'Late since' : 'By'} {by.text}
                            </span>
                          </span>
                        ) : null}
                      </span>
                      <span className="edify-home__item-go">
                        {verb}
                        <ChevronRight {...GLYPH} />
                      </span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          ) : (
            <Nothing words={todos.emptyMessage} />
          )}
        </Card>
      ) : null}

      {issues ? (
        <Card id="ph-home-issues" title="What holds schools back" icon={TrendingUp} more={issues.footerLink} resolve={resolve}>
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
            <Nothing words={issues.emptyMessage} />
          )}
        </Card>
      ) : null}

      <Card id="ph-home-quick" title="Quick access" icon={LayoutGrid} resolve={resolve}>
        <ul className="edify-home__shortcuts" role="list">
          {quick.map(({ label, href, icon: Icon }) => (
            <li key={href}>
              <Link href={href} className="edify-home__shortcut">
                <span className="edify-home__shortcut-glyph">
                  <Icon aria-hidden="true" />
                </span>
                <span className="edify-home__shortcut-label">{label}</span>
              </Link>
            </li>
          ))}
        </ul>
      </Card>

      {dates ? (
        <Card id="ph-home-dates" title="Your next dates" icon={CalendarDays} more={dates.footerLink} resolve={resolve}>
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
            <Nothing words={dates.emptyMessage} />
          )}
        </Card>
      ) : null}

      {rest.length ? (
        <div data-ph="page" data-home-rest="">
          <PhoneBlocks blocks={rest} pagePath={pagePath} drawerHref={drawerHref} selectable={false} />
        </div>
      ) : null}
    </div>
  );
}
