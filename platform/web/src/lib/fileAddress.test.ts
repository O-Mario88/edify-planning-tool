import { describe, expect, it } from 'vitest';

import { isFileHref } from './fileAddress';

describe('isFileHref', () => {
  it.each(['/loans/export.xlsx', '/target-distribution/import/template', '/accounts/batch-payments?export=advances', '?export=xlsx', '/exports/clusters', '/my-plan?format=csv', '/leave/abc/attachment', '/uploads/bulk-completion/visit/template?period=month', '/uploads/bulk-completion/batch/b1/report', '/performance-conversation/r1/document/mid_year?format=docx', '/help/export/complete', '/help/export/role/program-lead', '/dashboard?export=xlsx&fy=2027', '/regional/program/files/follow-up/f1', '/regional/program/oversight/export?tab=ssa', '/regional/program/gaps/no-visit/export?fy=2027', '/regional/program/reports/r1/report.docx', '/edtech/files/photo/f1', '/edtech/oversight/export?tab=core'])('%s is a file, so it is not fetched ahead', (href) => {
    expect(isFileHref(href)).toBe(true);
  });
  it.each(['/loans', '/schools/abc?tab=ssa', '/budget/export-drawer?fy=2027', '?period=month', '#drawer=%2Floans%2Fexport.xlsx', '/core-schools-oversight?tab=core_visits', '/uploads/bulk-completion/visit', '/uploads/bulk-completion/batch/b1', '/performance-conversation/r1/document/mid_year', '/dashboard?view=staffing', '/regional/program/reports/r1', '/regional/program/follow-ups/f1', '/edtech/oversight?tab=core'])('%s is a page', (href) => {
    expect(isFileHref(href)).toBe(false);
  });
});
