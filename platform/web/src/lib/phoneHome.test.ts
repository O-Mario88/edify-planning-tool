import { describe, expect, it } from 'vitest';

import { barOf, greetingAt, kindOf, shortFigure, splitTodo } from './phoneHome';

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
