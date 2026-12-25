import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import { SsaUploadCenterView } from './SsaUploadCenterView';

describe('SsaUploadCenterView', () => {
  it('takes the planned activities sheet and links to the SSA upload page', () => {
    const html = renderToStaticMarkup(<SsaUploadCenterView />);
    expect(html).toContain('Bulk Upload Center');
    expect(html).toContain('Planned Activities Completion CSV');
    expect(html).toContain('href="/api/uploads/planned-activities"');
    expect(html).toMatch(/href="\/ssa\/upload\/?"/);
    expect(html).toContain('type="file"');
    expect(html).toContain('completion_status');
    expect(html).not.toContain('Assessment Date');
  });
});
