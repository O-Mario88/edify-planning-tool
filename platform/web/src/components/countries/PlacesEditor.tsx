'use client';

/*
 * A country's places, typed one under another: a province, its districts,
 * their sectors. Each button uses the country's own word for the level. A
 * place opens to show what is under it, so a long list stays short.
 */
import { ChevronRight, Plus, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import type { Levels } from '@/lib/onboarding';
import { changePlace, countPlaces, levelsUsed, newPlace, pathTo, plural } from '@/lib/places';
import type { PlaceNode } from '@/lib/places';

import { BUTTON_OUTLINE } from '../blocks/buttons';
import { FIELD, HINT } from './fields';

const ICON = 'inline-flex size-10 shrink-0 items-center justify-center rounded-[var(--radius-control)] text-[var(--edify-text-muted)] hover:bg-[var(--edify-surface-soft)] focus-visible:outline-2 focus-visible:outline-[var(--brand-primary)]';
const DANGER = 'mt-1 block text-[12.5px] font-semibold text-[#be123c] dark:text-[var(--edify-danger)]';

interface PlacesEditorProps {
  readonly tree: readonly PlaceNode[];
  readonly levels: Levels;
  readonly wrong: { readonly id: number | null; readonly problem: string } | null;
  readonly onChange: (tree: readonly PlaceNode[]) => void;
}

export function PlacesEditor({ tree, levels, wrong, onChange }: PlacesEditorProps) {
  const [open, setOpen] = useState<ReadonlySet<number>>(new Set());
  const [undo, setUndo] = useState<{ readonly name: string; readonly before: readonly PlaceNode[]; readonly after: readonly PlaceNode[] } | null>(null);
  const [focus, setFocus] = useState<{ readonly id: number } | null>(null);
  const root = useRef<HTMLDivElement>(null);
  const words = levelsUsed(levels);
  const counts = countPlaces(tree, levels);

  // What needs correcting is opened and reached, wherever it is.
  const [shown, setShown] = useState(wrong);
  if (wrong !== shown) {
    setShown(wrong);
    if (wrong?.id) {
      setOpen(new Set([...open, ...pathTo(tree, wrong.id)]));
      setFocus({ id: wrong.id });
    }
  }
  useEffect(() => {
    if (focus) root.current?.querySelector<HTMLInputElement>(`[data-place="${focus.id}"]`)?.focus();
  }, [focus]);

  const add = (parent: PlaceNode | null) => {
    const child = newPlace();
    onChange(parent ? changePlace(tree, parent.id, (n) => ({ ...n, under: [...n.under, child] })) : [...tree, child]);
    // A new region opens at once, because it needs a district.
    setOpen(new Set([...open, parent ? parent.id : child.id]));
    setFocus({ id: child.id });
    setUndo(null);
  };
  const remove = (node: PlaceNode) => {
    const after = changePlace(tree, node.id, () => null);
    onChange(after);
    setUndo(node.name.trim() || node.under.length > 0 ? { name: node.name.trim() || 'the place', before: tree, after } : null);
  };
  const clear = () => {
    const after: readonly PlaceNode[] = [];
    onChange(after);
    setOpen(new Set());
    setUndo({ name: 'every place', before: tree, after });
  };
  const toggle = (node: PlaceNode) => {
    const next = new Set(open);
    if (!next.delete(node.id)) next.add(node.id);
    setOpen(next);
  };

  const rows = (nodes: readonly PlaceNode[], level: number, parent: PlaceNode | null) => {
    const word = words[level]!;
    const lower = word.toLowerCase();
    const below = words[level + 1];
    return (
      <ul className={level === 0 ? 'mt-2 space-y-2' : 'ml-3 mt-2 space-y-2 border-l border-[var(--edify-border)] pl-3 sm:ml-5'}>
        {nodes.map((node, i) => {
          const called = node.name.trim() || `${lower} ${i + 1}`;
          const isOpen = open.has(node.id);
          const bad = wrong?.id === node.id;
          return (
            <li key={node.id}>
              <div className="flex items-center gap-1">
                {below ? (
                  <button type="button" className={ICON} onClick={() => toggle(node)} aria-expanded={isOpen} aria-label={`${plural(below)} in ${called}`} title={`${isOpen ? 'Hide' : 'Show'} ${plural(below)}`}>
                    <ChevronRight size={18} aria-hidden className={isOpen ? 'rotate-90' : ''} />
                  </button>
                ) : null}
                <input
                  className={`${FIELD.replace('mt-1 ', '')} min-w-0 max-w-sm flex-1`} data-place={node.id} value={node.name} maxLength={200} autoComplete="off"
                  aria-label={parent ? `${word} ${i + 1} in ${parent.name.trim() || 'this place'}` : `${word} ${i + 1}`} placeholder={`${word} name`}
                  aria-invalid={bad || undefined} aria-describedby={bad ? 'places-wrong' : undefined}
                  onChange={(e) => {
                    onChange(changePlace(tree, node.id, (n) => ({ ...n, name: e.target.value })));
                    setUndo(null);
                  }}
                  onKeyDown={(e) => {
                    // Enter goes on to the next one, and never sends the form.
                    if (e.key !== 'Enter' || e.nativeEvent.isComposing) return;
                    e.preventDefault();
                    if (node.name.trim()) add(parent);
                  }}
                />
                {below && !isOpen && node.under.length > 0 ? <span className="shrink-0 text-[12.5px] font-medium text-[var(--edify-text-muted)]">{node.under.length.toLocaleString('en')}<span className="max-sm:sr-only"> {node.under.length === 1 ? below.toLowerCase() : plural(below)}</span></span> : null}
                <button type="button" className={ICON} onClick={() => remove(node)} aria-label={`Remove ${called}`} title={`Remove ${called}`}>
                  <Trash2 size={17} aria-hidden />
                </button>
              </div>
              {bad ? <span id="places-wrong" role="alert" className={DANGER}>{wrong.problem}</span> : null}
              {below && isOpen ? rows(node.under, level + 1, node) : null}
            </li>
          );
        })}
        <li>
          <button type="button" className={BUTTON_OUTLINE} onClick={() => add(parent)}>
            <Plus size={16} aria-hidden />
            {`Add ${lower}`}
            {parent ? <span className="sr-only">{` in ${parent.name.trim() || 'this place'}`}</span> : null}
          </button>
        </li>
      </ul>
    );
  };

  if (words.length < 2) return <p className={HINT}>Name the first two levels to type places here.</p>;
  return (
    <div ref={root} role="group" aria-label="Places">
      <div className={`${HINT} flex flex-wrap items-center gap-x-3`}>
        <p role="status">{counts[0] ? `${counts.flatMap((n, i) => (n > 0 ? [`${words[i]!}: ${n.toLocaleString('en')}`] : [])).join(', ')}.` : 'Nothing added yet.'}</p>
        {tree.length > 0 ? <button type="button" className="font-semibold text-[var(--brand-primary-text)] underline" onClick={clear}>Clear the list</button> : null}
      </div>
      {rows(tree, 0, null)}
      {wrong && wrong.id === null ? <span role="alert" className={DANGER}>{wrong.problem}</span> : null}
      {undo && undo.after === tree ? (
        <p role="status" className={`${HINT} flex items-center gap-2`}>
          {`Removed ${undo.name}.`}
          <button type="button" className="font-semibold text-[var(--brand-primary-text)] underline" onClick={() => { onChange(undo.before); setUndo(null); }}>Put it back</button>
        </p>
      ) : null}
    </div>
  );
}
