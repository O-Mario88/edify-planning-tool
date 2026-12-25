import { describe, expect, it } from 'vitest';

import { isFileHref } from './fileAddress';

describe('isFileHref', () => {
  it.each(['/loans/export.xlsx', '/target-distribution/import/template', '/accounts/batch-payments?export=advances', '?export=xlsx', '/exports/clusters', '/my-plan?format=csv', '/leave/abc/attachment'])('%s is a file, so it is not fetched ahead', (href) => {
    expect(isFileHref(href)).toBe(true);
  });
  it.each(['/loans', '/schools/abc?tab=ssa', '/budget/export-drawer?fy=2027', '?period=month', '#drawer=%2Floans%2Fexport.xlsx', '/core-schools-oversight?tab=core_visits'])('%s is a page', (href) => {
    expect(isFileHref(href)).toBe(false);
  });
});
