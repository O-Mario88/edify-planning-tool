/**
 * What the School Directory's row menu and tick bar open, by the same
 * addresses the web opens (web: lib/schoolDirectory.ts rowActionHref). The
 * app draws every one of them itself. Pure, so it is tested apart from the
 * screen.
 */

/** Where one row's action goes: a form over the list, a planning form, or the school. */
export type SchoolAction =
  | { readonly kind: 'cluster' | 'project' | 'schedule' | 'profile'; readonly schoolId: string }
  | { readonly kind: 'form'; readonly path: string };

export function rowAction(key: string, school: { readonly id: string; readonly schoolId: string }): SchoolAction {
  switch (key) {
    case 'add_to_cluster':
    case 'change_cluster':
      return { kind: 'cluster', schoolId: school.id };
    case 'assign_to_project':
      return { kind: 'project', schoolId: school.id };
    case 'schedule':
      return { kind: 'schedule', schoolId: school.schoolId };
    case 'reassign_owner':
      return { kind: 'form', path: `/schools/${encodeURIComponent(school.schoolId)}/transfer-owner` };
    case 'take':
      return { kind: 'form', path: `/schools/${encodeURIComponent(school.id)}/take` };
    default:
      return { kind: 'profile', schoolId: school.id };
  }
}

/** A tick bar's form for the ticked schools. */
export function tickedForm(form: string, schoolIds: readonly string[]): string {
  return `${form}?school_ids=${schoolIds.map(encodeURIComponent).join(',')}`;
}
