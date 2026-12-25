/** The offline page and its worker, from the outbox script the shell loads (server only). */
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import { offlinePage } from './offlinePage';
import { serviceWorker } from './serviceWorker';

export function offlineHtml(): string {
  return offlinePage(readFileSync(join(process.cwd(), 'public/field-outbox.js'), 'utf8'));
}

export function workerScript(): string {
  return serviceWorker(createHash('sha256').update(offlineHtml()).digest('hex').slice(0, 12));
}
