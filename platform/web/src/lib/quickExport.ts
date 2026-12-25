/** The route that hands an export or a file download on to the gateway. */
export const QUICK_EXPORT_PATH = '/api/quick-export';

/**
 * The query the gateway's export reads: which page's file, and that page's
 * own filters. The proxy rewrites an export's address (/budget/export?fy=2027)
 * to this route with ?target=, but a production build of Next hands the
 * handler the address as it was asked for, without the rewrite's query, so
 * the page is then read from the path.
 */
export function quickExportQuery(asked: URL): URLSearchParams {
  const query = new URLSearchParams(asked.searchParams);
  const path = asked.pathname.replace(/\/$/, '');
  if (path !== QUICK_EXPORT_PATH) query.set('target', path);
  return query;
}
