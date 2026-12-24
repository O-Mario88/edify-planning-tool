import { describe, expect, it } from 'vitest';

import { quickExportQuery } from './quickExport';

const ask = (address: string) => quickExportQuery(new URL(address, 'http://localhost:3000')).toString();

describe('quickExportQuery', () => {
  it('reads the rewritten address', () => {
    expect(ask('/api/quick-export?target=%2Fbudget%2Fexport&fy=2027')).toBe('target=%2Fbudget%2Fexport&fy=2027');
  });

  it('reads the address as it was asked for, which a production build hands on', () => {
    expect(ask('/debriefs/weekly-report/pdf?week=2026-12-14')).toBe('week=2026-12-14&target=%2Fdebriefs%2Fweekly-report%2Fpdf');
    expect(ask('/projects/export/')).toBe('target=%2Fprojects%2Fexport');
  });

  it("does not let a page's own query name another file", () => {
    expect(ask('/budget/export?target=%2Fschools')).toBe('target=%2Fbudget%2Fexport');
  });
});
