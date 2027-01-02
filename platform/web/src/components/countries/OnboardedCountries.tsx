'use client';

/*
 * The countries that have a copy of Edify, how far a new one has come, and
 * what can be done with each. While one is being set up the list is read
 * again every few seconds.
 */
import Link from 'next/link';
import { useEffect, useState } from 'react';

import { ADD_COUNTRY_PATH, isMoving, onboardingState } from '@/lib/onboarding';
import type { OnboardedCountry, OnboardingList } from '@/lib/onboarding';

import { Badge } from '../blocks/Badge';
import { BUTTON_OUTLINE, BUTTON_PRIMARY } from '../blocks/buttons';
import { Card } from '../blocks/Card';
import { DESTRUCTIVE, FIELD, HINT, LABEL, NoticeLine } from './fields';
import { askOnboarding } from './onboardingClient';

const EVERY = 4000;
const MIN_RULES = 10;

type Action = 'open' | 'pause' | 'resume' | 'retry' | 'invite';

function Row({ country, places, done }: { country: OnboardedCountry; places: OnboardingList['places']; done: () => Promise<void> }) {
  const [asking, setAsking] = useState<'' | 'open' | 'pause'>('');
  const [rules, setRules] = useState('');
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState('');
  const [notice, setNotice] = useState('');
  const state = onboardingState(country.state);
  const act = async (action: Action, said = '') => {
    setBusy(true);
    setProblem('');
    setNotice('');
    try {
      await askOnboarding(`/${country.code}/${action}`, JSON.stringify({ dataRules: action === 'open' ? rules.trim() : '' }));
      setAsking('');
      setNotice(said);
      await done();
    } catch (error) {
      setProblem(error instanceof Error ? error.message : 'That did not work. Please try again.');
    } finally {
      setBusy(false);
    }
  };
  const open = country.state === 'live' || country.state === 'ready';
  return (
    <li id={`country-${country.code}`} data-country-row={country.code} className="border-t border-[var(--edify-border)] py-3 first:border-t-0">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h3 className="font-bold">{country.name}</h3>
        <Badge tone={state.tone}>{state.label}</Badge>
        <span className="text-[12.5px] text-[var(--edify-text-muted)]">
          {country.settings.currency} · {country.settings.timeZone.replaceAll('_', ' ')} · {country.existing ? 'The first copy, where it has always been' : (places.find((p) => p.name === country.place)?.label ?? country.place)}
        </span>
        {country.existing ? null : (
          <span className="ml-auto flex flex-wrap gap-2">
            {open ? <a className={BUTTON_OUTLINE} href={`/c/${country.code}/login`}>Go to its sign-in page</a> : null}
            {country.state === 'ready' ? <button type="button" className={BUTTON_PRIMARY} disabled={busy} onClick={() => setAsking('open')}>Open {country.name}</button> : null}
            {country.state === 'live' ? <button type="button" className={BUTTON_OUTLINE} disabled={busy} onClick={() => setAsking('pause')}>Pause</button> : null}
            {country.state === 'paused' ? <button type="button" className={BUTTON_PRIMARY} disabled={busy} onClick={() => void act('resume', `${country.name} is opening again.`)}>Open again</button> : null}
            {country.state === 'failed' ? <button type="button" className={BUTTON_PRIMARY} disabled={busy} onClick={() => void act('retry')}>Try again</button> : null}
          </span>
        )}
      </div>
      {country.state === 'requested' || country.state === 'building' ? (
        <p role="status" className={HINT}>{country.step || 'Waiting for the hosting place to start.'}</p>
      ) : null}
      {country.problem ? <p role="alert" className="mt-1 text-[13px] font-semibold text-[#be123c] dark:text-[var(--edify-danger)]">{country.problem}</p> : null}
      {country.invitation ? (
        <div className="mt-2">
          <p className={HINT}>Send this link to the first administrator. It works once, and lets them choose their password.</p>
          <div className="mt-1 flex flex-wrap items-center gap-2">
            <input readOnly aria-label={`Invitation link for ${country.name}`} className={`${FIELD} !mt-0 min-w-0 flex-1`} value={country.invitation} onFocus={(e) => e.target.select()} />
            <button type="button" className={BUTTON_OUTLINE} onClick={() => void navigator.clipboard.writeText(country.invitation).then(() => setNotice('The link is copied.'), () => setProblem('The link could not be copied. Select it and copy it yourself.'))}>Copy link</button>
          </div>
        </div>
      ) : null}
      {open && !country.existing ? (
        <button type="button" className="mt-2 text-[13px] font-semibold text-[var(--brand-primary-text)] hover:underline disabled:opacity-60" disabled={busy} onClick={() => void act('invite', 'A new link is being made. It will show here in a moment.')}>
          {country.invitation ? 'Make a new link' : 'Make a new link for the first administrator'}
        </button>
      ) : null}
      {asking === 'open' ? (
        <form className="mt-3 max-w-2xl" onSubmit={(e) => { e.preventDefault(); if (rules.trim().length < MIN_RULES) setProblem('Say how the country’s data law is met, in a sentence.'); else void act('open', `${country.name} is open.`); }}>
          <label className={LABEL}>
            How is {country.name}’s data protection law met?
            <textarea className={FIELD} name="dataRules" rows={2} value={rules} autoFocus onChange={(e) => { setRules(e.target.value); setProblem(''); }} />
            <span className={HINT}>For example, the certificate number, or that the data is kept in the country. It is kept with your name and today’s date.</span>
          </label>
          <span className="mt-2 flex gap-2">
            <button type="submit" className={BUTTON_PRIMARY} disabled={busy}>{busy ? 'Opening…' : `Open ${country.name} to its people`}</button>
            <button type="button" className={BUTTON_OUTLINE} onClick={() => setAsking('')}>Not yet</button>
          </span>
        </form>
      ) : null}
      {asking === 'pause' ? (
        <div className="mt-3" role="group" aria-label={`Pause ${country.name}`}>
          <p className="text-[13px] font-medium">Nobody in {country.name} will be able to use Edify until you open it again. Nothing is deleted.</p>
          <span className="mt-2 flex gap-2">
            <button type="button" className={DESTRUCTIVE} disabled={busy} onClick={() => void act('pause', `${country.name} is paused.`)}>Pause {country.name}</button>
            <button type="button" className={BUTTON_OUTLINE} onClick={() => setAsking('')}>Keep it open</button>
          </span>
        </div>
      ) : null}
      <NoticeLine problem={problem} notice={notice} />
    </li>
  );
}

export function OnboardedCountries({ initial }: { initial: OnboardingList }) {
  const [list, setList] = useState(initial);
  const [settling, setSettling] = useState(0);
  const [stale, setStale] = useState('');
  const read = async () => {
    try {
      setList(await askOnboarding<OnboardingList>(''));
      setStale('');
    } catch (error) {
      setStale(error instanceof Error ? error.message : 'The list could not be read again.');
    }
  };
  const moving = isMoving(list.countries) || settling > 0;
  useEffect(() => {
    if (!moving) return;
    const timer = setInterval(() => {
      setSettling((n) => Math.max(0, n - 1));
      void read();
    }, EVERY);
    return () => clearInterval(timer);
  }, [moving]);
  // What was asked for reaches the country's copy a few seconds later.
  const done = async () => {
    setSettling(5);
    await read();
  };
  return (
    <Card label="Countries on Edify">
      <div className="flex flex-wrap items-center gap-3">
        <div>
          <h2 className="text-[length:var(--edify-text-title-size)] font-bold">Countries on Edify</h2>
          <p className={HINT}>Each has its own database and its own copy of the app. People in one never see another’s.</p>
        </div>
        <Link href={ADD_COUNTRY_PATH} className={`${BUTTON_PRIMARY} ml-auto`}>Add a country</Link>
      </div>
      <ul className="mt-3">{list.countries.map((c) => <Row key={c.code} country={c} places={list.places} done={done} />)}</ul>
      <NoticeLine problem={stale} notice="" />
    </Card>
  );
}
