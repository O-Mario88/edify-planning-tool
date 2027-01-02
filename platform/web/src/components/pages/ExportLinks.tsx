import type { PageAction } from '@/gen/edify/screens/v1/page_pb';

import { EDIFY_BTN_OUTLINE } from './EdifyDashboardChrome';

/** The page's own export files, which the gateway offers only to a role that may run them. */
export function ExportLinks({ actions, only = [] }: { readonly actions: readonly PageAction[]; readonly only?: readonly string[] }) {
  return actions
    .filter((action) => action.key.startsWith('export_') && (!only.length || only.includes(action.key)))
    .map((action) => (
      <a key={`${action.key}:${action.label}`} href={action.href} download className={EDIFY_BTN_OUTLINE}>
        <span>{action.label}</span>
      </a>
    ));
}
