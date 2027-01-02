import { groupWidths } from '../ui/page/groupWidths';

// A heading over two columns is as wide as both, in the columns' order.
it('gives each heading the width of its columns', () => {
  expect(groupWidths([{ span: 1 }, { span: 2 }, { span: 2 }], [100, 60, 70, 80, 90])).toEqual([100, 130, 170]);
  expect(groupWidths([], [100])).toEqual([]);
});
