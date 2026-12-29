/**
 * The Regional EdTech Lead's Home on a phone (components/phone/PhoneHome):
 * how the page's answer reads in a phone's width. Pure, so it is tested apart
 * from the page.
 */
import type { PageBlock } from '@/gen/edify/screens/v1/page_pb';

import { home } from './home';

/** A Home whose to-dos and dates stand side by side (backend internal/edtech, sideBySide). */
export function isPairedHome(blocks: readonly PageBlock[]): boolean {
  return blocks.some((block) => block.group === 'home-pair');
}

/** What is asked, and which: "Renew the agreement: Kampala Computers". */
export function splitTodo(text: string): { title: string; detail: string } {
  const at = text.indexOf(': ');
  return at < 0 ? { title: text, detail: '' } : { title: text.slice(0, at), detail: text.slice(at + 2) };
}

const KINDS: readonly [RegExp, string, string][] = [
  [/report/i, 'report', 'Write'],
  [/repair|fault|vendor/i, 'repair', 'Ask'],
  [/agreement/i, 'agreement', 'Renew'],
  [/follow up/i, 'follow', 'Follow up'],
];

/** The to-do's icon, and the word its row ends in. */
export function kindOf(title: string): { kind: string; verb: string } {
  const [, kind = 'other', verb = 'Open'] = KINDS.find(([is]) => is.test(title)) ?? [];
  return { kind, verb };
}

const SHORT: Readonly<Record<string, string>> = {
  'Assigned schools reached': 'Schools reached',
  'Core fully supported': 'Core supported',
  'Training attendances': 'Training attendances',
  'Schools using technology': 'Using devices',
};

/** A figure for a tile a quarter of the phone wide: "79/104". */
export function shortFigure(label: string, value: string): { label: string; value: string } {
  return { label: SHORT[label] ?? label, value: value.replace(' of ', '/') };
}

export function barOf(fraction: number): string {
  return `${Math.round(Math.min(Math.max(fraction, 0), 1) * 100)}%`;
}

/** The part of the country's day, as /home greets (backend internal/home, greeting). */
export function greetingAt(now: Date, timeZone: string = home().timeZone): string {
  const hour = Number(new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone }).format(now));
  return hour < 12 ? 'Good morning' : hour < 17 ? 'Good afternoon' : 'Good evening';
}
