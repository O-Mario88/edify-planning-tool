'use client';

/*
 * Add a country (docs/migration/203): choose it, check what was filled in,
 * type its places or give a file of them, name the first administrator, and say where it
 * runs. The country's own database and copy of the app are then made with no
 * change to the code (internal/countryhost).
 */
import { useRouter } from 'next/navigation';
import { useRef, useState } from 'react';

import { countriesHref, formFor, placesTemplate, specOf } from '@/lib/onboarding';
import type { CountryFact, CountryForm, HostingPlace, Levels, PlacesRead } from '@/lib/onboarding';
import { linesOf, placeList } from '@/lib/placeLists';
import type { PlaceList } from '@/lib/placeLists';
import { levelsUsed, placesOf, withPlaces } from '@/lib/places';
import type { PlaceNode } from '@/lib/places';

import { BUTTON_OUTLINE, BUTTON_PRIMARY } from '../blocks/buttons';
import { Card } from '../blocks/Card';
import { FIELD, HINT, LABEL, NoticeLine } from './fields';
import { askOnboarding } from './onboardingClient';
import { PlacesEditor } from './PlacesEditor';

const TITLE = 'text-[length:var(--edify-text-title-size)] font-bold';
const GRID = 'mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-4';

const LANGUAGE = typeof Intl.DisplayNames === 'function' ? new Intl.DisplayNames('en', { type: 'language' }) : null;

function Section({ title, hint, children }: { title: string; hint: string; children: React.ReactNode }) {
  return (
    <Card label={title}>
      <h2 className={TITLE}>{title}</h2>
      <p className={HINT}>{hint}</p>
      {children}
    </Card>
  );
}

const EMPTY: CountryForm = {
  code: '', name: '', currency: '', minorUnits: 0, timeZone: '', dialCode: '', south: '', north: '', west: '', east: '', language: 'en', languages: '',
  levels: { region: '', district: '', subCounty: '', parish: '' }, headOffice: '', adminName: '', adminEmail: '', place: '',
};

export function AddCountry({ facts, taken, places }: { facts: readonly CountryFact[]; taken: readonly string[]; places: readonly HostingPlace[] }) {
  const router = useRouter();
  const up = places.filter((p) => p.up);
  const [form, setForm] = useState<CountryForm>({ ...EMPTY, place: up.length === 1 ? (up[0]?.name ?? '') : '' });
  const [tree, setTree] = useState<readonly PlaceNode[]>([]);
  const [filled, setFilled] = useState<PlaceList | 'reading' | 'failed' | null>(null);
  const [read, setRead] = useState('');
  const [wrongPlace, setWrongPlace] = useState<{ id: number | null; problem: string } | null>(null);
  const [wrong, setWrong] = useState<{ field: string; problem: string } | null>(null);
  const [problem, setProblem] = useState('');
  const [busy, setBusy] = useState<'' | 'file' | 'send'>('');
  const chosen = useRef('');
  const file = useRef<HTMLInputElement>(null);
  const root = useRef<HTMLFormElement>(null);

  const change = (part: Partial<CountryForm>) => {
    setForm((f) => ({ ...f, ...part }));
    setWrong(null);
  };
  const changeLevel = (level: keyof Levels, value: string) => {
    setForm((f) => ({ ...f, levels: { ...f.levels, [level]: value } }));
    setWrong(null);
    setWrongPlace(null);
  };
  const fill = async (code: string) => {
    setFilled('reading');
    try {
      const list = await placeList(code);
      // Another country may have been chosen, or a place typed, meanwhile.
      if (chosen.current !== code) return;
      if (list) setTree((t) => withPlaces(t, linesOf(list)));
      setFilled(list);
    } catch {
      if (chosen.current === code) setFilled('failed');
    }
  };
  const choose = (code: string) => {
    chosen.current = code;
    void fill(code);
    const fact = facts.find((f) => f.code === code);
    if (fact) setForm(formFor(fact, form));
    setTree([]);
    setRead('');
    setWrongPlace(null);
    setWrong(null);
    setProblem('');
  };

  const input = (field: keyof CountryForm, label: string, hint = '', more: React.InputHTMLAttributes<HTMLInputElement> = {}) => {
    const bad = wrong?.field === field;
    return (
      <label className={LABEL}>
        {label}
        <input className={FIELD} name={field} value={String(form[field])} onChange={(e) => change({ [field]: e.target.value })} aria-invalid={bad || undefined} aria-describedby={`${field}-note`} {...more} />
        <span id={`${field}-note`} className={bad ? 'mt-1 text-[12.5px] font-semibold text-[#be123c] dark:text-[var(--edify-danger)]' : HINT}>{bad ? wrong.problem : hint}</span>
      </label>
    );
  };

  const readFile = async (chosen: File | undefined) => {
    setRead('');
    setWrong(null);
    if (!chosen) return;
    setBusy('file');
    try {
      const query = new URLSearchParams({ name: chosen.name, ...form.levels });
      const { places: found } = await askOnboarding<PlacesRead>(`/places?${query}`, chosen);
      setTree((t) => withPlaces(t, found));
      setWrongPlace(null);
      setRead(`Added the places in ${chosen.name}. Check them below.`);
    } catch (error) {
      setWrong({ field: 'file', problem: error instanceof Error ? error.message : 'The file could not be read.' });
    } finally {
      // The same file can be chosen again once it is corrected.
      if (file.current) file.current.value = '';
      setBusy('');
    }
  };

  const downloadTemplate = () => {
    const url = URL.createObjectURL(new Blob([placesTemplate(form.levels)], { type: 'text/csv' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = `places-${form.code.toLowerCase()}.csv`;
    link.click();
    URL.revokeObjectURL(url);
  };

  const send = async (event: React.FormEvent) => {
    event.preventDefault();
    setProblem('');
    const typed = placesOf(tree, form.levels);
    const request = specOf(form, 'places' in typed ? typed.places : []);
    // The form is read from the top: what is wrong above the places comes first.
    if ('problem' in typed && (!('problem' in request) || request.field === 'places')) {
      setWrong(null);
      setWrongPlace({ ...typed });
      if (typed.id === null) root.current?.querySelector<HTMLElement>('[data-places] button')?.focus();
      return;
    }
    if ('problem' in request) {
      setWrong(request);
      root.current?.querySelector<HTMLElement>(`[name="${request.field}"]`)?.focus();
      return;
    }
    setBusy('send');
    try {
      await askOnboarding('', JSON.stringify(request));
      router.push(countriesHref(form.code));
      router.refresh();
    } catch (error) {
      setProblem(error instanceof Error ? error.message : 'The country could not be added.');
      setBusy('');
    }
  };

  const zones = facts.find((f) => f.code === form.code)?.zones ?? [];
  const levels = form.levels;
  const danger = 'mt-1 text-[12.5px] font-semibold text-[#be123c] dark:text-[var(--edify-danger)]';

  return (
    <form ref={root} onSubmit={send} className="space-y-4" noValidate>
      <Section title="Country" hint="Choosing the country fills in the rest of its details. Check them before you go on.">
        <div className={GRID}>
          <label className={LABEL}>
            Country
            <select className={FIELD} name="code" value={form.code} onChange={(e) => choose(e.target.value)} aria-invalid={wrong?.field === 'code' || undefined}>
              <option value="" disabled>Choose a country</option>
              {facts.map((f) => (
                <option key={f.code} value={f.code} disabled={taken.includes(f.code)}>{f.name}{taken.includes(f.code) ? ' (already added)' : ''}</option>
              ))}
            </select>
            {wrong?.field === 'code' ? <span className={danger}>{wrong.problem}</span> : null}
          </label>
          {form.code ? (
            <>
              {input('name', 'Name in the App')}
              {input('currency', 'Currency', 'Amounts are kept in whole units of it.', { maxLength: 3 })}
              {input('dialCode', 'Telephone Code', '', { inputMode: 'tel' })}
              <label className={LABEL}>
                Time Zone
                {zones.length > 1 ? (
                  <select className={FIELD} name="timeZone" value={form.timeZone} onChange={(e) => change({ timeZone: e.target.value })}>
                    {zones.map((zone) => <option key={zone} value={zone}>{zone.replaceAll('_', ' ')}</option>)}
                  </select>
                ) : (
                  <input className={FIELD} name="timeZone" value={form.timeZone} onChange={(e) => change({ timeZone: e.target.value })} />
                )}
                {wrong?.field === 'timeZone' ? <span className={danger}>{wrong.problem}</span> : null}
              </label>
              <label className={LABEL}>
                Main Language
                <select className={FIELD} name="language" value={form.language} onChange={(e) => change({ language: e.target.value })}>
                  {form.languages.split(',').map((l) => l.trim()).filter(Boolean).map((l) => <option key={l} value={l}>{LANGUAGE?.of(l) ?? l}</option>)}
                </select>
                <span className={HINT}>The app itself is in English.</span>
              </label>
            </>
          ) : null}
        </div>
        {form.code ? (
          <details className="mt-4" open={wrong?.field === 'south' || undefined}>
            <summary className="cursor-pointer text-[13px] font-semibold text-[var(--brand-primary-text)]">Map limits</summary>
            <p className={HINT}>A school’s location outside these is refused as a mistake. They reach about 20 km past the border.</p>
            <div className={GRID}>
              {input('south', 'South', '', { inputMode: 'decimal' })}
              {input('north', 'North', '', { inputMode: 'decimal' })}
              {input('west', 'West', '', { inputMode: 'decimal' })}
              {input('east', 'East', '', { inputMode: 'decimal' })}
            </div>
          </details>
        ) : null}
      </Section>

      {form.code ? (
        <>
          <Section title="Places" hint="What each level is called there, then the places themselves. The first two levels are needed; the others can be left empty.">
            <div className={GRID}>
              {(['region', 'district', 'subCounty', 'parish'] as const).map((level, i) => (
                <label key={level} className={LABEL}>
                  Level {i + 1}
                  <input className={FIELD} name={level} value={levels[level]} onChange={(e) => changeLevel(level, e.target.value)} />
                  {wrong?.field === level ? <span className={danger}>{wrong.problem}</span> : null}
                </label>
              ))}
            </div>
            <div data-places className="mt-5">
              <h3 className="text-[14px] font-bold">{`${form.name}’s places`}</h3>
              {filled === 'reading' ? <p role="status" className={HINT}>Filling in its places…</p> : null}
              {filled === 'failed' ? (
                <p role="alert" className={danger}>
                  Its ready-made list could not be loaded. <button type="button" className="underline" onClick={() => void fill(form.code)}>Try again</button>, or add the places yourself.
                </p>
              ) : null}
              {filled && typeof filled === 'object' ? <p className={HINT}>{`Filled in from the ${filled.asOf} list of the ${filled.source}. ${filled.note} Check it, and change anything that is wrong.`.replace('  ', ' ')}</p> : null}
              <PlacesEditor key={form.code} tree={tree} levels={levels} wrong={wrongPlace} onChange={(next) => { setTree(next); setWrongPlace(null); setWrong(null); }} />
            </div>
            <div className="mt-5 grid gap-4 border-t border-[var(--edify-border)] pt-4 sm:grid-cols-2">
              <div className={LABEL}>
                <label htmlFor="places-file">Have a long list? Add it from a file (.xlsx or .csv)</label>
                <input ref={file} id="places-file" name="file" type="file" accept=".xlsx,.csv" className="mt-1 max-w-full text-[14px] font-medium" disabled={busy !== ''} aria-describedby="file-note"
                  onChange={(e) => void readFile(e.target.files?.[0])} />
                <span id="file-note" role="status" className={wrong?.field === 'file' ? danger : HINT}>
                  {wrong?.field === 'file' ? wrong.problem : busy === 'file' ? 'Reading the file…' : read || `One line for each place, with the columns ${levelsUsed(levels).join(', ')}. It adds to what is typed above.`}
                </span>
                <button type="button" className={`${BUTTON_OUTLINE} mt-2 self-start`} onClick={downloadTemplate}>Download a file to fill in</button>
              </div>
              {input('headOffice', `Each ${levels.district || 'district'} near the head office (optional)`, 'Visits there are costed as the shorter journey. Separate them with commas.')}
            </div>
          </Section>

          <Section title="First administrator" hint="This person chooses their own password from a link, then adds everyone else in the country. Only they can open it at first.">
            <div className={GRID}>
              {input('adminName', 'Full Name', '', { autoComplete: 'off' })}
              {input('adminEmail', 'Email Address', '', { type: 'email', autoComplete: 'off' })}
            </div>
          </Section>

          <Section title="Where it runs" hint="The country gets a database and a copy of the app of its own there. No other country can open them.">
            {up.length === 0 ? <p role="alert" className={danger}>No hosting place is running just now, so a country cannot be added.</p> : (
              <fieldset className="mt-3 space-y-2">
                <legend className="sr-only">Where it runs</legend>
                {places.map((p) => (
                  <label key={p.name} className="flex items-center gap-2 text-[14px] font-medium">
                    <input type="radio" name="place" value={p.name} checked={form.place === p.name} disabled={!p.up} onChange={() => change({ place: p.name })} />
                    {p.label}{p.up ? '' : ' (not running)'}
                  </label>
                ))}
                {wrong?.field === 'place' ? <span className={danger}>{wrong.problem}</span> : null}
              </fieldset>
            )}
          </Section>

          <div className="flex flex-wrap items-center gap-3">
            <button type="submit" className={`${BUTTON_PRIMARY} disabled:opacity-60`} disabled={busy !== '' || filled === 'reading' || up.length === 0}>{busy === 'send' ? 'Adding…' : `Add ${form.name || 'the country'}`}</button>
            <span className={HINT}>Setting up takes a few minutes. Nobody can sign in there until you open it.</span>
            <NoticeLine problem={problem} notice="" />
          </div>
        </>
      ) : null}
    </form>
  );
}
