'use client';

/*
 * A record's one Actions menu (owner, 2026-09-26): it opens at its button and
 * drops down (owner, 2026-09-27). An action the record cannot take stays on
 * the list, greyed, with its reason under it.
 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react';

export interface RowAction {
  readonly key: string;
  readonly label: string;
  readonly enabled: boolean;
  readonly reason: string;
  readonly href: string;
  /** Runs on the page instead of opening href (a revocation asks its reason in place). */
  readonly onSelect?: () => void;
}

/** Between the button and its list, and the list and the window's edge. */
const gap = 4;

/**
 * Where the list opens: down from the button and right-aligned on it, up when
 * only that side has room, and never past the window's edge.
 */
export function placeOf(button: { left: number; right: number; top: number; bottom: number }, list: { width: number; height: number }, view: { width: number; height: number }) {
  const below = view.height - button.bottom - gap;
  const up = list.height > below && button.top - gap > below;
  const most = Math.max(gap, view.width - list.width - gap);
  return {
    left: Math.min(Math.max(gap, button.right - list.width), most),
    top: up ? Math.max(gap, button.top - list.height - gap) : button.bottom + gap,
  };
}
export function RowActions({ subject, actions, compact = false }: { subject: string; actions: readonly RowAction[]; compact?: boolean }) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);
  // The list is fixed, so nothing places it at its button but this. It is
  // shown in the browser's top layer, where no table or card clips it, and
  // follows its button as the page scrolls (static/js/top-layer.js).
  useLayoutEffect(() => {
    const menu = list.current;
    if (!open || !menu) return;
    menu.showPopover?.();
    const place = () => {
      if (!button.current) return;
      const at = placeOf(button.current.getBoundingClientRect(), menu.getBoundingClientRect(), { width: window.innerWidth, height: window.innerHeight });
      menu.style.left = `${at.left}px`;
      menu.style.top = `${at.top}px`;
    };
    place();
    window.addEventListener('scroll', place, true);
    window.addEventListener('resize', place);
    return () => {
      window.removeEventListener('scroll', place, true);
      window.removeEventListener('resize', place);
    };
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const close = (event: MouseEvent) => ref.current && !ref.current.contains(event.target as Node) && setOpen(false);
    const escape = (event: KeyboardEvent) => event.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', close);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('mousedown', close);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);
  if (!actions.length) return null;
  // The existing row menu (templates/components/row_actions.html).
  return (
    <div className="row-menu" data-row-actions="" ref={ref}>
      <button ref={button} type="button" className="row-menu__trigger" aria-haspopup="menu" aria-expanded={open} aria-label={`Actions for ${subject}`} onClick={() => setOpen(!open)}>
        {compact ? null : <span data-word="">Actions</span>}
        <svg className={`row-menu__caret ${open ? 'is-open' : ''}`} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2.5} aria-hidden="true">
          <path strokeLinecap="round" strokeLinejoin="round" d="M19 9l-7 7-7-7" />
        </svg>
      </button>
      {open ? (
        <div ref={list} popover="manual" className="row-menu__list" role="menu" style={{ inset: 'auto', margin: 0 }}>
          {actions.map((action) =>
            action.enabled && action.onSelect ? (
              <button
                key={`${action.key}:${action.label}`}
                type="button"
                role="menuitem"
                className="row-menu__item"
                onClick={() => {
                  setOpen(false);
                  action.onSelect?.();
                }}
              >
                {action.label}
              </button>
            ) : action.enabled ? (
              <a key={`${action.key}:${action.label}`} role="menuitem" href={action.href} className="row-menu__item" onClick={() => setOpen(false)}>
                {action.label}
              </a>
            ) : (
              <button key={`${action.key}:${action.label}`} type="button" role="menuitem" aria-disabled="true" className="row-menu__item">
                {action.label}
                {action.reason ? <span className="row-menu__reason">{action.reason}</span> : null}
              </button>
            ),
          )}
        </div>
      ) : null}
    </div>
  );
}
