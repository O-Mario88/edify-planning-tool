/** Each heading over several columns is as wide as they are together. */
export function groupWidths(groups: readonly { readonly span: number }[], widths: readonly number[]): number[] {
  let from = 0;
  return groups.map(({ span }) => {
    const width = widths.slice(from, from + span).reduce((sum, each) => sum + each, 0);
    from += span;
    return width;
  });
}
