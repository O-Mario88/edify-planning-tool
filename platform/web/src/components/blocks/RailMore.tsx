'use client';

/*
 * The end of a tab rail: tabs that do not fit fold into a "More" menu, the
 * chosen one always staying in the rail, as the existing web does
 * (static/js/micro-ux.js, fitRails; the look is its stylesheet's). A rail is
 * one row that never scrolls sideways (owner, 2026-09-06), so without this a
 * tab past its end could not be reached.
 *
 * Put it last inside the rail. The folded tabs stay where they are, hidden;
 * choosing one in the menu presses it.
 */
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';

const TABS = 'a, button';
const CHOSEN = '[aria-selected="true"], [aria-pressed="true"], [aria-current]';

/** Which tabs stay in a rail: the chosen one wherever it is, and those before
 *  the first that does not fit beside it and More. */
export function fitting(widths: readonly number[], chosen: number, available: number): readonly boolean[] {
  let used = chosen >= 0 ? (widths[chosen] ?? 0) : 0;
  let full = false;
  return widths.map((width, index) => {
    if (index === chosen) return true;
    if (full || used + width > available) {
      full = true;
      return false;
    }
    used += width;
    return true;
  });
}

const useBrowserLayout = typeof window === 'undefined' ? useEffect : useLayoutEffect;

/** `inTabs`: the rail is a tablist, which may hold tabs alone, so More is one of them. */
export function RailMore({ watch, inTabs = false }: { watch?: string; inTabs?: boolean }) {
  const more = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [folded, setFolded] = useState<readonly { readonly index: number; readonly label: string }[]>([]);
  const id = useId();

  const tabs = () =>
    [...(more.current?.parentElement?.children ?? [])].filter((child): child is HTMLElement => child instanceof HTMLElement && child !== more.current && child.matches(TABS));

  useBrowserLayout(() => {
    const rail = more.current?.parentElement;
    const holder = rail?.parentElement;
    if (!rail || !holder) return undefined;
    let last = '';
    const fit = () => {
      const all = tabs();
      all.forEach((tab) => tab.removeAttribute('data-rail-folded'));
      if (more.current) more.current.hidden = true;
      let stays: readonly boolean[] = all.map(() => true);
      if (rail.clientWidth > 0 && rail.scrollWidth > rail.clientWidth + 1 && more.current) {
        more.current.hidden = false;
        // Tabs the phone's own rule hides have no width and are its own to list.
        const widths = all.map((tab) => tab.getBoundingClientRect().width);
        stays = fitting(widths, all.findIndex((tab) => tab.matches(CHOSEN)), rail.clientWidth - more.current.getBoundingClientRect().width - 1);
      }
      all.forEach((tab, index) => tab.toggleAttribute('data-rail-folded', !stays[index]));
      const next = all.flatMap((tab, index) => (stays[index] ? [] : [{ index, label: (tab.textContent ?? '').replace(/\s+/g, ' ').trim() }]));
      if (more.current) more.current.hidden = next.length === 0;
      const key = JSON.stringify(next);
      if (key !== last) {
        last = key;
        setFolded(next);
      }
    };
    fit();
    const seen = new ResizeObserver(fit);
    seen.observe(holder);
    void document.fonts?.ready.then(fit);
    return () => seen.disconnect();
  }, [watch]);

  const place = () => {
    const at = button.current?.getBoundingClientRect();
    const list = menu.current;
    if (!at || !list) return;
    list.style.top = `${at.bottom + 4}px`;
    list.style.left = `${Math.max(8, Math.min(at.right - list.offsetWidth, window.innerWidth - list.offsetWidth - 8))}px`;
  };

  return (
    <div ref={more} className="edify-rail-more" hidden={folded.length === 0} data-rail-more="">
      <button ref={button} type="button" className="edify-rail-more__toggle" popoverTarget={id} aria-haspopup="menu" {...(inTabs ? { role: 'tab', 'aria-selected': false } : {})}>
        More <span className="edify-rail-more__count">{folded.length || ''}</span>
      </button>
      <div
        ref={menu}
        id={id}
        popover="auto"
        role="menu"
        className="edify-rail-more__menu"
        style={{ inset: 'auto', margin: 0 }}
        onToggle={(event) => {
          if (event.newState !== 'open') return;
          place();
          menu.current?.querySelector<HTMLElement>('[role=menuitem]')?.focus({ preventScroll: true });
        }}
      >
        {folded.map(({ index, label }) => (
          <button
            key={index}
            type="button"
            role="menuitem"
            className="edify-rail-more__item"
            onClick={() => {
              menu.current?.hidePopover();
              tabs()[index]?.click();
            }}
          >
            {label}
          </button>
        ))}
      </div>
    </div>
  );
}
