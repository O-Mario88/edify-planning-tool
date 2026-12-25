/**
 * The pages the app draws from their components (PageScreen) before the menu
 * loads, by web path. Once it loads, the menu marks every page the feed draws
 * for this reader (apps.mobile_feed NATIVE_PAGES, NavItem.native).
 */
export const PAGE_PATHS: readonly string[] = [
  '/dashboard',
  '/planning',
  '/my-plan',
  '/clusters',
  '/calendar',
  '/core-schools',
  '/programme-schools',
  '/todos',
  '/actions/mine',
  '/debriefs',
  '/cluster-oversight',
  '/core-schools-oversight',
  '/partner-oversight',
  '/projects/monitoring',
  '/fund-requests/weekly',
  '/team-performance',
  '/projects',
  '/escalations',
  '/extra-work',
  '/budget',
  '/work-plan',
  '/decision-log',
  '/my-targets',
  '/my-coaching',
  '/loans',
  '/priorities',
  '/my-performance',
  '/my-professional-development',
  '/personal-time-off',
  '/schools/closed',
];

/** The education technology pages, all drawn by the app; their files and exports open on the web. */
export function isEdTechPage(path: string): boolean {
  return /^\/edtech\/(?!files\/)(?!.*\/export$)[\w\-/]+$/.test(path);
}
