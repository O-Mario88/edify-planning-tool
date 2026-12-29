import { create } from '@bufbuild/protobuf';
import { describe, expect, it } from 'vitest';

import { PageBlockSchema, PageListItemSchema, PageMetricSchema, PageRowSchema } from '@/gen/edify/screens/v1/page_pb';

import { barOf, greetingAt, kindOf, listRow, loanRow, needRow, roleHomeOf, shortFigure, shortVerb, shownFigures, splitTodo, tileOf } from './phoneHome';

describe('the EdTech Lead’s Home on a phone', () => {
  it('splits a to-do into what is asked and which', () => {
    expect(splitTodo('Renew or end the agreement: Kampala Computers')).toEqual({ title: 'Renew or end the agreement', detail: 'Kampala Computers' });
    expect(splitTodo('Check the plan')).toEqual({ title: 'Check the plan', detail: '' });
  });

  it('ends each row in the word for its own step', () => {
    expect(kindOf('Send the EdTech report').verb).toBe('Write');
    expect(kindOf('Ask the vendor about the repair').verb).toBe('Ask');
    expect(kindOf('Something new')).toEqual({ kind: 'other', verb: 'Open' });
  });

  it('shortens a figure, and keeps a name it does not know', () => {
    expect(shortFigure('Assigned schools reached', '79 of 104')).toEqual({ label: 'Schools reached', value: '79/104' });
    expect(shortFigure('New figure', '5')).toEqual({ label: 'New figure', value: '5' });
  });

  it('greets by the country’s clock and keeps a bar within its track', () => {
    expect(greetingAt(new Date('2026-12-29T10:42:00Z'), 'Africa/Kampala')).toBe('Good afternoon');
    expect(greetingAt(new Date('2026-12-29T05:00:00Z'), 'Africa/Kampala')).toBe('Good morning');
    expect(barOf(1.4)).toBe('100%');
  });
});

describe('the other roles’ own Homes on a phone', () => {
  const same = (href: string) => href;
  const hrefOf = (action: { href: string }) => action.href;
  const strip = [create(PageBlockSchema, { kind: { case: 'strip', value: { metrics: [] } } })];

  it('knows each by its page, and the dashboard by its reader', () => {
    expect(roleHomeOf('/dashboard', 'RegionalProgramLead', strip)).toBe('program');
    expect(roleHomeOf('/dashboard/', 'RegionalVicePresident', strip)).toBeNull();
    expect(roleHomeOf('/business-transformation/overview', 'BusinessTransformationOfficer', strip)).toBe('officer');
    expect(roleHomeOf('/mfi-portal/dashboard', 'MfiLoanOfficer', strip)).toBe('lender');
    expect(roleHomeOf('/mfi-portal/dashboard', 'MfiLoanOfficer', [])).toBeNull();
    expect(roleHomeOf('/business-transformation/overview', 'CountryDirector', strip)).toBeNull();
  });

  it('keeps a short button and shortens one that would squeeze the row', () => {
    expect(shortVerb('Follow up')).toBe('Follow up');
    expect(shortVerb('Send reminder')).toBe('Remind');
    expect(shortVerb('Open Schools & Coverage')).toBe('Open');
  });

  it('gives an issue both its places: the list behind it and what to do', () => {
    const item = create(PageListItemSchema, {
      title: '601 schools have no visit planned in Uganda',
      lines: ['Of 665 schools due a visit.', 'Follow-up sent with Sarah Okello, due 7 Jan 2027'],
      tone: 'alert',
      badges: [{ text: 'Act now', tone: 'danger' }],
      actions: [{ label: 'Open follow-up', href: '/f/1', enabled: true }, { label: 'See the list', href: '/gaps', enabled: true }],
    });
    expect(listRow(item, same, hrefOf)).toMatchObject({ act: '/f/1', href: '/gaps', verb: 'Open', say: 'Open follow-up', tone: 'alert', due: '7 Jan', tag: { text: 'Act now', tone: 'alert' } });
  });

  it('reads a need’s reason, date and button from its row', () => {
    const row = create(PageRowSchema, { cells: [{ text: 'Kasawo Hill Primary', href: '/loans/1' }, { text: 'Record this month' }, { text: '5 Jan', badge: true, tone: 'warning' }, { actions: [{ label: 'Record repayment', href: '/loans/1/pay', enabled: true }] }] });
    expect(needRow(row, same, hrefOf)).toMatchObject({ title: 'Kasawo Hill Primary', detail: 'Record this month', due: '5 Jan', tone: 'caution', href: '/loans/1', act: '/loans/1/pay', verb: 'Record' });
  });

  it('names a loan by its number, and says nothing of money that is not known', () => {
    const columns = ['School', 'Number', 'Principal left', 'Next payment', 'State'];
    const row = (left: string) => create(PageRowSchema, { cells: [{ text: 'Nakifuma Hill Primary', href: '/loans/2' }, { text: 'EDT-19' }, { text: left }, { text: '—' }, { pills: [{ text: 'Late', tone: 'none' }] }] });
    expect(loanRow(row('—'), columns, same)).toMatchObject({ detail: 'EDT-19', tag: { text: 'Late', tone: 'alert' } });
    expect(loanRow(row('1,200,000'), columns, same).detail).toBe('EDT-19 · 1,200,000 left');
  });

  it('gives a figure with nothing to say yet up for one that has', () => {
    const metrics = [['Priorities', '—'], ['Visits planned', '6.6%'], ['Done', '100%'], ['Core on pace', '0%'], ['SSA improved', '64.1%']].map(([label, value]) => create(PageMetricSchema, { label: label ?? '', value: value ?? '' }));
    expect(shownFigures(metrics, 4).map((metric) => metric.label)).toEqual(['Visits planned', 'Done', 'Core on pace', 'SSA improved']);
    expect(shownFigures(metrics.slice(0, 3), 4)).toHaveLength(3);
  });

  it('keeps a tile’s own colour, and all its words for a screen reader', () => {
    expect(tileOf(create(PageMetricSchema, { label: 'Overdue', value: 'UGX 0', helper: '0 loans', tone: 'danger' }))).toEqual({ label: 'Overdue', value: 'UGX 0', spoken: 'Overdue: UGX 0. 0 loans', tone: 'alert' });
  });
});
