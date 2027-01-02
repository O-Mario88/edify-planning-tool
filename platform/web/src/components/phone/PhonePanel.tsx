/*
 * A titled card of record details as the app draws it (PagePanelView.tsx):
 * its title, badges and the line under it, then its parts in the page's
 * order: sub-headings, paragraphs, fields ("Label: value", one to a line),
 * data rows with their figures ruled right, linked lists and a meter.
 */
import type { CSSProperties } from 'react';

import { ChevronRight } from 'lucide-react';

import type { PagePanel, PagePanelItem } from '@/gen/edify/screens/v1/page_pb';

import { withDrawer } from '@/lib/feedPage';
import { isFigure } from '@/lib/figureLine';
import { isStepper } from '@/lib/presentBlocks';

import { FigureLine } from '../page/FigureLine';
import { PeriodStepper } from '../page/PeriodStepper';
import { SsaDetailPanel, isSsaDetailPanel, ssaModelFromPanel } from '../blocks/SsaDetailPanel';
import { phoneTone } from './tone';

function Item({ item, resolve }: { item: PagePanelItem; resolve: (href: string) => string }) {
  const kind = item.kind;
  switch (kind.case) {
    case 'heading':
      return <h3 data-ph="panel-heading">{kind.value}</h3>;
    case 'text':
      return (
        <p data-ph="panel-text" data-ph-tone={phoneTone(item.tone)}>
          <FigureLine text={kind.value} />
        </p>
      );
    case 'fields':
      return (
        <div>
          {kind.value.facts.map((field, index) => (
            <p key={`${field.label}-${index}`} data-ph="panel-field" data-pair={kind.value.facts.every(({ value }) => value.length <= 24) || undefined}>
              <span>
                {field.label}<span data-ph="panel-colon">: </span>
              </span>
              {field.href ? <a href={resolve(field.href)}>{field.value}</a> : <b>{field.value}</b>}
            </p>
          ))}
        </div>
      );
    case 'rows':
      return (
        <div>
          {kind.value.rows.map((row, index) => (
            <div key={index} data-ph="data-row">
              <span data-ph="data-line">
                <span data-ph="data-label">{row.label}</span>
                <span data-ph="data-value" data-ph-tone={phoneTone(row.tone)}>
                  {row.value}
                </span>
              </span>
              {row.meta ? <span data-ph="data-meta">{row.meta}</span> : null}
            </div>
          ))}
        </div>
      );
    case 'links':
      if (isStepper(kind.value.links)) return <PeriodStepper links={kind.value.links} resolve={resolve} phone />;
      if (kind.value.links.length > 1 && kind.value.links.every((link) => link.caption && link.href && !link.drawer)) {
        // Pages or records, each with a line about it: rows that open, as in the app.
        return (
          <div data-ph="link-rows">
            {kind.value.links.map((link) => (
              <a key={`${link.text}-${link.caption}`} data-ph="link-row" href={resolve(link.href)}>
                <span data-ph="link-row-words">
                  <span data-ph="link-text">{link.text}</span>
                  {isFigure(link.caption) ? null : <span data-ph="link-caption">{link.caption}</span>}
                </span>
                {isFigure(link.caption) ? <span data-ph="data-value">{link.caption}</span> : null}
                <ChevronRight size={18} aria-hidden="true" />
              </a>
            ))}
          </div>
        );
      }
      return (
        <div data-ph="panel-links">
          {kind.value.links.map((link) => {
            const words = (
              <>
                <span data-ph="link-text">{link.text}</span>
                {link.caption ? <span data-ph="link-caption">{link.caption}</span> : null}
              </>
            );
            return link.href ? (
              <a key={`${link.text}-${link.caption}`} data-ph="panel-link" href={link.drawer ? withDrawer('', resolve(link.href)) : resolve(link.href)}>
                {words}
              </a>
            ) : (
              <span key={`${link.text}-${link.caption}`} data-ph="panel-link">
                {words}
              </span>
            );
          })}
        </div>
      );
    case 'meter':
      return (
        <div data-ph="panel-meter">
          <span data-ph="meter-figure">
            {kind.value.value} <span data-ph="link-caption">{kind.value.label}</span>
          </span>
          <span data-ph="meter-track" aria-hidden="true">
            <span data-ph="meter-fill" style={{ '--ph-fill': `${Math.min(100, Math.max(0, kind.value.fraction * 100))}%` } as CSSProperties} />
          </span>
        </div>
      );
    default:
      return null;
  }
}

/** bare: inside a card that switches between parts, drawn flat (a ruled
 *  section of that card) rather than as a card inside the card. */
export function PhonePanel({ panel, resolve, bare = false }: { panel: PagePanel; resolve: (href: string) => string; bare?: boolean }) {
  if (isSsaDetailPanel(panel)) {
    return <SsaDetailPanel model={ssaModelFromPanel(panel)} />;
  }
  const hasHead = panel.title !== '' || panel.badges.length > 0;
  return (
    <section data-ph={bare ? 'panel-flat' : 'card'} aria-label={panel.title || undefined}>
      {hasHead ? (
        <div data-ph="panel-head">
          <div data-ph="panel-title-line">
            <h2 data-ph="table-title">{panel.title}</h2>
            {panel.badges.map((badge) => (
              <span key={badge.text} data-ph="panel-badge">
                {badge.text}
              </span>
            ))}
          </div>
          {panel.subtitle ? <p data-ph="panel-subtitle">{panel.subtitle}</p> : null}
        </div>
      ) : null}
      <div data-ph="panel-body">
        {panel.items.map((item, index) => (
          <Item key={index} item={item} resolve={resolve} />
        ))}
      </div>
    </section>
  );
}
