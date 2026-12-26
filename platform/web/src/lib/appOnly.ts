/** Roles whose work lives only in the Edify app: Home, messages and notifications are not theirs on the web. */
const APP_ONLY_ROLES: ReadonlySet<string> = new Set(['ClusterLeader']);

export function appOnlyRole(role: string | undefined): boolean {
  return APP_ONLY_ROLES.has(role ?? '');
}
