/**
 * The pages the person came through, newest last, so that Android's Back
 * and the iPhone's edge swipe return to the page before this one. Pure, so
 * it is tested without a device.
 */
import { isRouteUrl } from '../screens/route/routeData';

export interface Route {
  readonly url: string;
  readonly label: string;
}

/** Never empty: the last one is the page on screen. */
export type RouteStack = readonly Route[];

/** Older pages than these are forgotten. */
const MOST_KEPT = 40;

/** What makes two addresses one page: the route planner keeps its day in its address, so changing the day is not a new page. */
function pageOf(url: string): string {
  return isRouteUrl(url) ? url.split('?')[0] : url;
}

export function currentOf(stack: RouteStack): Route {
  return stack[stack.length - 1];
}

/** Opens a page over this one. The page on screen is not repeated, and opening the one just left goes back to it. */
export function push(stack: RouteStack, next: Route): RouteStack {
  const page = pageOf(next.url);
  if (pageOf(currentOf(stack).url) === page) {
    return [...stack.slice(0, -1), next];
  }
  const before = stack[stack.length - 2];
  if (before && pageOf(before.url) === page) {
    return [...stack.slice(0, -2), next];
  }
  return [...stack, next].slice(-MOST_KEPT);
}

/** A page's own back link: to the page before when that is where it leads, and otherwise in this page's place. */
export function backTo(stack: RouteStack, next: Route): RouteStack {
  const before = stack[stack.length - 2];
  return before && pageOf(before.url) === pageOf(next.url) ? stack.slice(0, -1) : [...stack.slice(0, -1), next];
}

/** The page before this one; the first page stays. */
export function pop(stack: RouteStack): RouteStack {
  return stack.length > 1 ? stack.slice(0, -1) : stack;
}
