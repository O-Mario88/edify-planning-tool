/*
 * The pieces of a Home on a phone, as the owner chose it (2026-12-26, "this
 * is the mobile homepage I want"; asked again for every role 2026-12-29):
 * the greeting band, the overview's figures, cards of rows to tap and Quick
 * access. /home draws the band; the roles whose Home is a page of their own
 * draw all of them (PhoneHome, PhoneRoleHome).
 */
import './phone.css';

import { ArrowRight, ChevronRight, Clock } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';

import type { HomeRow } from '@/lib/phoneHome';

import Link from '../page/FeedLink';

const GLYPH = { className: 'edify-home-glyph', 'aria-hidden': true } as const;

/** The band: Edify's lockup, the greeting and who the reader is. */
export function HomeBand({ greeting, role }: { greeting: string; role: string }) {
  return (
    <header className="edify-home__hero edify-inverse-surface">
      <div className="edify-home__wordmark">
        {/* eslint-disable-next-line @next/next/no-img-element */}
        <img className="edify-home__wordmark-logo" src="/static/images/logo.png" alt="Edify" width={72} height={30} />
        <span className="edify-home__wordmark-rule" aria-hidden="true" />
        <span className="edify-home__wordmark-product">
          Planning &amp;
          <br />
          Monitoring
        </span>
      </div>
      <h1 className="edify-page-title edify-home__greeting">
        <span className="edify-home__greeting-words">{greeting}</span>
      </h1>
      <p className="edify-home__subtitle">Here’s what needs you today</p>
      {role ? <p className="edify-home__role">{role}</p> : null}
    </header>
  );
}

export function HomeCard({ id, title, icon: Icon, more, children }: { id: string; title: string; icon: LucideIcon; more?: { text: string; href: string } | undefined; children: ReactNode }) {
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
          <Link href={more.href} className="edify-home__see-all">
            {more.text}
            <ArrowRight {...GLYPH} />
          </Link>
        ) : null}
      </div>
      {children}
    </section>
  );
}

export function HomeNothing({ words }: { words: string }) {
  return (
    <div className="edify-home__empty">
      <p className="edify-home__empty-copy">{words}</p>
    </div>
  );
}

export interface HomeFigureTile {
  readonly label: string;
  readonly value: string;
  readonly spoken: string;
  readonly href: string;
  readonly icon: LucideIcon;
  readonly tone: string;
}

function Tile({ label, value, spoken, href, icon: Icon, tone }: HomeFigureTile) {
  const inside = (
    <>
      <Icon {...GLYPH} style={{ color: 'var(--tone-ink)' }} />
      <span className="edify-home__figure-value" aria-hidden="true">
        {value}
      </span>
      <span className="edify-home__figure-label" aria-hidden="true">
        {label}
      </span>
      <span className="sr-only">{spoken}</span>
    </>
  );
  const look = `edify-home__figure edify-home__figure--${tone}`;
  return href ? (
    <Link href={href} className={look}>
      {inside}
    </Link>
  ) : (
    <div className={look}>{inside}</div>
  );
}

/** The overview card. Figures of money are too wide for a quarter of a phone: `wide` sets two to the row. */
export function HomeFigures({ title, note, figures, wide = false }: { title: string; note: string; figures: readonly HomeFigureTile[]; wide?: boolean }) {
  return (
    <section className="edify-home__card edify-home__overview" aria-labelledby="ph-home-figures">
      <div className="edify-home__card-head">
        <h2 id="ph-home-figures" className="edify-home__card-title">
          {title}
        </h2>
        <span className="edify-home__date">{note}</span>
      </div>
      <ul className="edify-home__figures" role="list" data-count={figures.length} data-wide={wide || undefined}>
        {figures.map((figure) => (
          <li key={figure.label}>
            <Tile {...figure} />
          </li>
        ))}
      </ul>
    </section>
  );
}

export function HomeRows({ rows, iconOf }: { rows: readonly HomeRow[]; iconOf: (row: HomeRow) => LucideIcon }) {
  return (
    <ul className="edify-home__list" role="list">
      {rows.map((row, index) => (
        <li key={`${row.title}-${index}`}>
          <Row row={row} icon={iconOf(row)} />
        </li>
      ))}
    </ul>
  );
}

function Row({ row, icon: Icon }: { row: HomeRow; icon: LucideIcon }) {
  const what = (
    <>
      <span className={`edify-home__item-mark edify-home__item-mark--${row.tone}`}>
        <Icon {...GLYPH} />
      </span>
      <span className="edify-home__item-body">
        <span className="edify-home__item-name">{row.title}</span>
        {row.detail ? <span className="edify-home__item-sub">{row.detail}</span> : null}
        {row.tag || row.due ? (
          <span className="edify-home__item-tags">
            {row.tag ? <span className={`edify-home__tag edify-home__tag--${row.tag.tone}`}>{row.tag.text}</span> : null}
            {row.due ? (
              <span className={`edify-home__due edify-home__due--${row.tone}`}>
                <Clock {...GLYPH} />
                {row.due}
              </span>
            ) : null}
          </span>
        ) : null}
      </span>
    </>
  );
  const go = (
    <>
      {row.verb}
      <ChevronRight {...GLYPH} />
    </>
  );
  // What the row is about and what to do about it can be two places: the
  // words open the first, the verb the second.
  if (row.href && row.act && row.act !== row.href) {
    return (
      <div className="edify-home__item" data-two="">
        <Link href={row.href} className="edify-home__item-about">
          {what}
        </Link>
        <Link href={row.act} className="edify-home__item-go" aria-label={`${row.say}: ${row.title}`}>
          {go}
        </Link>
      </div>
    );
  }
  const href = row.act || row.href;
  return href ? (
    <Link href={href} className="edify-home__item">
      {what}
      <span className={`edify-home__item-go${row.verb ? '' : ' edify-home__item-go--quiet'}`}>{go}</span>
    </Link>
  ) : (
    <div className="edify-home__item">{what}</div>
  );
}

export function HomeQuick({ items, icon }: { items: readonly { label: string; href: string; icon: LucideIcon }[]; icon: LucideIcon }) {
  return (
    <HomeCard id="ph-home-quick" title="Quick access" icon={icon}>
      <ul className="edify-home__shortcuts" role="list">
        {items.map(({ label, href, icon: Icon }) => (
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
    </HomeCard>
  );
}
