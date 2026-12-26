/**
 * The parts of a page a link may name ("/dashboard…#completion-reviews").
 * The web finds them by the element's id; a page's blocks carry no ids, so
 * the phone knows each by the heading it starts with.
 */
import type { PageBlock } from '../../gen/edify/screens/v1/page_pb';

const HEADINGS: Readonly<Record<string, string>> = {
  // A Program Lead's completed work to approve (plreview's register).
  'completion-reviews': 'Waiting on you',
  'planning-monitor': 'Planning Monitor',
};

/** Where the named part starts among the page's blocks, or -1. */
export function anchorIndex(blocks: readonly PageBlock[], anchor: string): number {
  const heading = HEADINGS[anchor];
  if (!heading) {
    return -1;
  }
  return blocks.findIndex(({ kind }) => (kind.case === 'panel' && kind.value.title === heading) || (kind.case === 'section' && kind.value === heading));
}
