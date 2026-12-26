/** The education technology pages, all drawn by the app; their files and exports open on the web. */
export function isEdTechPage(path: string): boolean {
  return /^\/edtech\/(?!files\/)(?!.*\/export$)[\w\-/]+$/.test(path);
}
