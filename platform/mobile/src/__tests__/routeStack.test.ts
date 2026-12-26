import { backTo, currentOf, pop, push } from '../shell/routeStack';
import type { RouteStack } from '../shell/routeStack';

const at = (url: string) => ({ url, label: '' });
const urls = (stack: RouteStack) => stack.map((route) => route.url);
const opened = (...pages: string[]) => pages.slice(1).reduce<RouteStack>((stack, url) => push(stack, at(url)), [at(pages[0])]);

describe('going back through the pages', () => {
  test('returns to each page in turn, and stays on the first', () => {
    const stack = opened('/home', '/my-plan', '/schools/s1');
    expect(urls(pop(stack))).toEqual(['/home', '/my-plan']);
    expect(urls(pop(pop(pop(stack))))).toEqual(['/home']);
  });

  test('a page opened again is not kept twice', () => {
    expect(urls(opened('/home', '/my-plan', '/my-plan'))).toEqual(['/home', '/my-plan']);
  });

  test('opening the page just left goes back to it, so two tabs do not pile up', () => {
    expect(urls(opened('/home', '/my-plan', '/home', '/my-plan', '/home'))).toEqual(['/home']);
  });

  test('another day of the route planner is the same page, on its new day', () => {
    const stack = opened('/home', 'route:planner?date=2026-12-26', 'route:planner?date=2026-12-27');
    expect(urls(stack)).toEqual(['/home', 'route:planner?date=2026-12-27']);
    expect(urls(push(push(stack, at('route:details?date=2026-12-27')), at('route:planner?date=2026-12-28')))).toEqual(['/home', 'route:planner?date=2026-12-28']);
  });

  test('a page’s own back link does not leave that page to come back to', () => {
    expect(urls(backTo(opened('/home', '/schools', '/schools/s1'), at('/schools')))).toEqual(['/home', '/schools']);
    expect(urls(backTo(opened('/home', '/todos', '/schools/s1'), at('/schools')))).toEqual(['/home', '/todos', '/schools']);
  });

  test('forgets the oldest pages, never the one on screen', () => {
    const stack = opened(...Array.from({ length: 90 }, (_, index) => `/page-${index}`));
    expect(stack).toHaveLength(40);
    expect(currentOf(stack).url).toBe('/page-89');
  });
});
