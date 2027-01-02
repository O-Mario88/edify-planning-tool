/**
 * The addresses the app hands to the browser: parts of the site that are not
 * pages of the app, and files, which the browser saves. Every other address
 * the app opens itself (App.tsx), and a page it turns out not to draw says
 * so then. Pure, so it is tested without a device.
 */
const SITE_ONLY =
  /^\/(?:admin|api|apply|auth|countries|country-admin|country-totals|design-preview|design-system|exports|loan-applications|login|logout|media|offline|password-reset|settings\/two-step|static)(?:\/|$)/;

const FILE =
  /(?:\/(?:[a-z-]+-export|export|download|template|pdf|attachments?|files?)(?:\/|$)|\.(?:csv|docx|pdf|xlsx)$|^\/my-professional-development\/(?:evidence|certificate)\/)/;

export function opensOnWeb(pathname: string): boolean {
  return SITE_ONLY.test(pathname) || FILE.test(pathname);
}

/** The gateway's words for a page it does not draw (screens/service.go). */
const NOT_DRAWN = /is not available here yet/;

/** Whether a refused page is one the app does not draw, not a server that is down. */
export function isNotDrawn(error: { readonly code: string; readonly message: string }): boolean {
  return error.code === 'unavailable' && NOT_DRAWN.test(error.message);
}
