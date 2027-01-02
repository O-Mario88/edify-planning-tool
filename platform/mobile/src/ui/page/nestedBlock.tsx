/**
 * A block inside another part of a page: under a table's open row, in a
 * record, in a form. PageBlocksView draws every kind and those parts are
 * among them, so they ask for a block here rather than import it back.
 */
import type { ComponentType } from 'react';

import type { PageBlock } from '../../gen/edify/screens/v1/page_pb';

type Drawing = ComponentType<{ readonly block: PageBlock }>;

let drawing: Drawing | null = null;

/** Called once, by PageBlocksView as it loads. */
export function drawNestedWith(view: Drawing): void {
  drawing = view;
}

export function NestedBlock({ block }: { readonly block: PageBlock }) {
  const View = drawing;
  return View ? <View block={block} /> : null;
}
