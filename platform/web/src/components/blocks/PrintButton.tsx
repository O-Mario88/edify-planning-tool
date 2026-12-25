'use client';

import type { ReactNode } from 'react';

/** Prints the page as it stands; the print rules in globals.css leave the shell off the paper. */
export function PrintButton({ className, children }: { className: string; children: ReactNode }) {
  return (
    <button type="button" className={className} data-action="print" onClick={() => window.print()}>
      {children}
    </button>
  );
}
