/**
 * Home (HomeScreenService: GetHome, GetHomeQueue, GetHomeTodoFigures) as the
 * existing Home draws it (templates/pages/home/index.html). The figures come
 * with GetHome still to be counted; the queue (and, when it says so, the
 * To-Do figures) fills them by key. Nothing is counted here.
 */
import type { GetHomeResponse, HomeFigure } from '@/gen/edify/screens/v1/home_pb';

/** Home's tone words (brand | info | plain | caution | alert | good) as the page's badge tones. */
const TONES: Readonly<Record<string, string>> = {
  brand: 'info',
  info: 'info',
  caution: 'warning',
  alert: 'danger',
  good: 'success',
};

export function homeTone(tone: string): string {
  return TONES[tone] ?? '';
}

/** A figure as the overview draws it: its value and tone, or still loading. */
export interface HomeFigureCard {
  readonly key: string;
  readonly label: string;
  readonly url: string;
  readonly iconSvg: string;
  readonly description: string;
  readonly value: string;
  /** Home's own tone word: the figure's class (edify-home__figure--{tone}). */
  readonly tone: string;
  readonly loading: boolean;
}

/** Each overview figure, with the queue's value and tone where it counted one. */
export function homeFigures(figures: readonly HomeFigure[], queue: readonly HomeFigure[]): HomeFigureCard[] {
  const counted = new Map(queue.map((f) => [f.key, f]));
  return figures.map((f) => {
    const shown = counted.get(f.key);
    const loading = f.loading && !shown;
    return {
      key: f.key,
      label: f.label,
      url: f.url,
      iconSvg: f.iconSvg,
      description: f.description,
      value: (shown ?? f).value,
      tone: (shown ?? f).tone || 'plain',
      loading,
    };
  });
}

/** Each role's hero figures, the one or two that decide today's work, drawn
 *  large and first (owner, 2026-11-20, doc 181 §6.1: a CCEO's are Overdue
 *  and Waiting on you). Every role has them (owner, 2026-11-20: "complete
 *  those to zero"): a role with its own plan leads with Overdue and To-Do,
 *  as a CCEO does (the partners); a desk role, whose Home is its To-Dos,
 *  with Critical and To-Do (the Country Director, IA, the Accountant). A
 *  role named here keeps its own. */
export const HERO_FIGURES: Readonly<Record<string, readonly string[]>> = {
  CCEO: ['overdue', 'waiting_me'],
};

/** The heroes for a role whose Home shows these figure keys. */
export function heroKeys(keys: readonly string[], roleTitle: string): readonly string[] {
  const named = HERO_FIGURES[roleTitle];
  if (named) return named;
  if (keys.includes('overdue')) return ['overdue', 'waiting_me'];
  if (keys.includes('critical')) return ['critical', 'waiting_me'];
  return [];
}

/** The overview's figures with the role's heroes first, each marked. A phone
 *  draws no heroes: its four tiles keep the order they came in, `place`
 *  (owner, 2026-12-26). */
export function heroFirst(cards: readonly HomeFigureCard[], roleTitle: string): (HomeFigureCard & { hero: boolean; place: number })[] {
  const heroes = heroKeys(cards.map((c) => c.key), roleTitle);
  const marked = cards.map((c, place) => ({ ...c, hero: heroes.includes(c.key), place }));
  return [
    ...heroes.flatMap((key) => marked.filter((c) => c.key === key)),
    ...marked.filter((c) => !c.hero),
  ];
}

/** The desk header's words: "Home · Admin", the greeting by name. */
export function homeHeader(home: GetHomeResponse): { eyebrow: string; title: string; description: string } {
  return {
    eyebrow: home.roleTitle ? `Home · ${home.roleTitle}` : 'Home',
    title: home.firstName ? `${home.greeting}, ${home.firstName}` : home.greeting,
    description: 'What needs you now, what is coming up, and where to go next.',
  };
}

/** The link to the To-Do page beside Priority actions, as the existing Home
 *  words it: "To-Dos 129" for a role whose rows are its own list (their
 *  figures come later), "View all 12" where the rows are the first To-Dos. */
export function todosLink(total: number | undefined, hasOwnRows: boolean): string {
  if (!total) return '';
  return `${hasOwnRows ? 'To-Dos' : 'View all'} ${total}`;
}

/** The overview's date: "Thu, Nov 19 · FY2027". */
export function homeDate(home: GetHomeResponse): string {
  return [home.todayLabel, home.fy ? `FY${home.fy}` : ''].filter(Boolean).join(' · ');
}
