'use client';

/*
 * Several files in one drawer field. The pages of one paper form are
 * photographed one after another on a phone, or chosen as photos and PDFs,
 * and the save joins them into one PDF; a message's files go as they are.
 * Each goes to the gateway at once and is listed in the order it was added;
 * the field's value is the kept files' ids.
 */
import { useRef, useState } from 'react';

import { MAX_PAGES, PAGE_ACCEPT, asJpeg, pagesValue } from '@/lib/photoPages';
import type { FormPage } from '@/lib/photoPages';
import { stageFile } from '@/lib/stageFile';

const BUTTON =
  'inline-flex min-h-11 cursor-pointer items-center justify-center rounded-[var(--radius-control)] border border-[var(--edify-border-strong)] bg-[var(--edify-surface-raised)] px-3 text-[length:var(--edify-text-label-size)] font-semibold text-[var(--edify-text)] hover:bg-[var(--edify-surface-muted)] focus-within:ring-2 focus-within:ring-[var(--edify-accent)] has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-60';

interface PagesControlProps {
  readonly id: string;
  readonly described?: string;
  readonly disabled?: boolean;
  /** Any files, sent as they are, rather than a form's pages: the most one field takes and the kinds it accepts. */
  readonly files?: { readonly most: number; readonly accept: string };
  readonly onPages: (value: string) => void;
}

export function PagesControl({ id, described, disabled, files: loose, onPages }: PagesControlProps) {
  const most = loose?.most ?? MAX_PAGES;
  const [pages, setPages] = useState<readonly FormPage[]>([]);
  const [note, setNote] = useState('');
  const held = useRef<readonly FormPage[]>([]);
  const count = useRef(0);
  const keep = (next: readonly FormPage[]) => {
    held.current = next;
    setPages(next);
    onPages(pagesValue(next));
  };
  const add = async (chosen: readonly File[]) => {
    const room = most - held.current.length;
    setNote(chosen.length > room ? `${loose ? 'One message' : 'One form'} takes ${most} files at most. The rest were not added.` : '');
    const files = chosen.slice(0, Math.max(0, room)).map((file) => ({ file, key: `page-${(count.current += 1)}` }));
    keep([...held.current, ...files.map(({ file, key }) => ({ key, name: file.name || 'Photo', staged: '', error: '' }))]);
    for (const { file, key } of files) {
      const answer = await stageFile(loose ? file : await asJpeg(file));
      keep(held.current.map((page) => (page.key === key ? { ...page, staged: answer.id, error: answer.error } : page)));
    }
  };
  const input = (label: string, inputId: string, camera: boolean) => (
    <label className={BUTTON}>
      {label}
      <input id={inputId} type="file" className="sr-only" accept={camera ? 'image/*' : (loose?.accept ?? PAGE_ACCEPT)} capture={camera ? 'environment' : undefined} multiple={!camera}
        disabled={disabled || pages.length >= most} aria-describedby={described}
        onChange={(event) => {
          const chosen = Array.from(event.target.files ?? []);
          event.target.value = '';
          void add(chosen);
        }} />
    </label>
  );
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap gap-2">
        {input(pages.length > 0 && !loose ? 'Photo of the next page' : 'Take a photo', `${id}-camera`, true)}
        {input('Choose files', id, false)}
      </div>
      {pages.length > 0 ? (
        <ol className="divide-y divide-[var(--edify-border)] rounded-[var(--radius-control)] border border-[var(--edify-border)]" aria-label={loose ? 'Files added' : 'Pages added'}>
          {pages.map((page, index) => (
            <li key={page.key} className="flex items-center justify-between gap-3 px-3 py-1.5 text-[length:var(--edify-text-label-size)]">
              <span className="min-w-0">
                <span className="block truncate">{index + 1}. {page.name}</span>
                {page.error ? <span role="alert" className="block text-[length:var(--edify-text-micro-size)] text-[var(--edify-danger,#b42318)]">{page.error}</span> : null}
                {!page.staged && !page.error ? <span className="block text-[length:var(--edify-text-micro-size)] text-[var(--edify-text-muted)]">Sending…</span> : null}
              </span>
              <button type="button" className="min-h-11 shrink-0 font-semibold text-[var(--edify-danger,#b42318)]" aria-label={`Remove ${page.name}`}
                onClick={() => keep(held.current.filter((other) => other.key !== page.key))}>
                Remove
              </button>
            </li>
          ))}
        </ol>
      ) : null}
      {note ? <p role="alert" className="text-[length:var(--edify-text-micro-size)] text-[var(--edify-danger,#b42318)]">{note}</p> : null}
    </div>
  );
}
