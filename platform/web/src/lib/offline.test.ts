import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { describe, expect, it } from 'vitest';

import { isDrawerPath } from './drawerLogic';
import type { FieldOutbox } from './fieldOutbox';
import { offlinePage } from './offlinePage';
import { serviceWorker } from './serviceWorker';

const script = readFileSync(fileURLToPath(new URL('../../public/field-outbox.js', import.meta.url)), 'utf8');

function outbox(): FieldOutbox {
  const window = { indexedDB: {} } as unknown as Window & typeof globalThis;
  new Function('window', script)(window);
  return window.EdifyFieldOutbox as FieldOutbox;
}

describe('the field outbox', () => {
  it('keeps field actions and nothing else', () => {
    const { takes } = outbox();
    for (const path of ['/my-plan/a1/complete-drawer', '/my-plan/a1/accountability', '/activities/a1/start', '/activities/a1/submit/action', '/activities/a1/evidence', '/partner/activities/a1/submit-action']) {
      expect(takes(path), path).toBe(true);
      expect(isDrawerPath(path), path).toBe(true);
    }
    for (const path of ['/fund-approvals/invoices/i1/confirm', '/activities/a1/closure/close', '/activities/a1/reopen', '/my-plan/a1/cancel-drawer', '/disbursements/drawer?item=a']) {
      expect(takes(path), path).toBe(false);
    }
  });
});

describe('the offline page', () => {
  const page = offlinePage(script);
  it('needs nothing it would have to fetch', () => {
    expect(page).not.toMatch(/<(link|img)\b|<script[^>]+src=|url\(/);
  });
  it('is marked for the worker to say the page it stands for did not load', () => {
    expect(page).toContain('data-offline-page>');
    expect(serviceWorker('v1')).toContain("html.replace('data-offline-page>'");
  });
});

describe('the service worker', () => {
  it('is a script, names its build and keeps only the offline page', () => {
    const worker = serviceWorker('abc123');
    expect(() => new Function(worker)).not.toThrow();
    expect(worker).toContain("'edify-offline-abc123'");
    expect(worker.match(/\.(add|addAll|put)\(/g)).toEqual(['.add(']);
  });
});
