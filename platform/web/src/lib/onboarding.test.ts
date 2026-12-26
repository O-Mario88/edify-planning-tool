import { create } from '@bufbuild/protobuf';
import { describe, expect, it } from 'vitest';

import { NavSectionSchema } from '@/gen/edify/screens/v1/navigation_pb';

import FACTS from './countryFacts.json';
import { UGANDA, home, homeAttribute, isUganda } from './home';
import type { CountryFact } from './onboarding';
import { countriesHere, formFor, onboardingState, placesTemplate, readsTotals, specOf, totalsRows, withCountries } from './onboarding';

const facts = FACTS as unknown as CountryFact[];
const fact = (code: string) => facts.find((f) => f.code === code)!;
const before = { adminName: 'Ada', adminEmail: 'Ada@Edify.test', place: 'here' };
const places = [{ region: 'Arusha', district: 'Meru' }];

describe('adding a country', () => {
  it('fills in what is known of the country', () => {
    const form = formFor(fact('TZ'), before);
    expect(form).toMatchObject({ code: 'TZ', name: 'Tanzania', currency: 'TZS', timeZone: 'Africa/Dar_es_Salaam', dialCode: '255', language: 'en' });
    expect(form.levels.subCounty).toBe('Ward');
    expect(form.languages.split(', ')).toContain('en');
  });

  it('can be sent for every country in the list', () => {
    for (const f of facts) {
      expect(specOf(formFor(f, before), places), f.name).toHaveProperty('spec');
    }
  });

  it('says what to correct, and where', () => {
    const form = formFor(fact('KE'), before);
    expect(specOf({ ...form, currency: 'KSh' + '1' }, places)).toMatchObject({ field: 'currency' });
    expect(specOf({ ...form, south: '9' }, places)).toMatchObject({ field: 'south' });
    expect(specOf({ ...form, south: '' }, places)).toMatchObject({ field: 'south' });
    expect(specOf(form, [])).toEqual({ field: 'file', problem: 'Choose the file that lists every sub-county.' });
    expect(specOf({ ...form, headOffice: 'Nairobi' }, places)).toMatchObject({ field: 'headOffice' });
    expect(specOf({ ...form, adminEmail: 'ada' }, places)).toMatchObject({ field: 'adminEmail' });
    expect(specOf({ ...form, place: '' }, places)).toMatchObject({ field: 'place' });
  });

  it('sends the tidy form', () => {
    const sent = specOf({ ...formFor(fact('TZ'), before), dialCode: '+255', headOffice: 'meru' }, places) as { spec: { settings: object; firstAdmin: object } };
    expect(sent.spec.settings).toMatchObject({ dialCode: '255', headOfficeDistricts: ['Meru'] });
    expect(sent.spec.firstAdmin).toEqual({ name: 'Ada', email: 'ada@edify.test' });
  });

  it('gives a file to fill in with the country’s own words', () => {
    expect(placesTemplate({ region: 'Region', district: 'District, or town', subCounty: 'Ward', parish: '' })).toBe('\uFEFFRegion,"District, or town",Ward\r\n');
  });
});

describe('the countries in the menu', () => {
  const menu = [create(NavSectionSchema, { items: [{ label: 'Home', url: '/home' }] })];
  const added = (role: string, here: string) => withCountries(menu, role, countriesHere(here)).flatMap((s) => s.items.map((i) => i.label)).slice(1);

  it('are for an administrator where countries are managed, and totals for the region', () => {
    expect(added('Admin', 'manage')).toEqual(['Countries', 'Country Totals']);
    expect(added('RegionalVicePresident', 'manage')).toEqual(['Country Totals']);
    expect(added('Admin', 'totals')).toEqual(['Country Totals']);
    expect(added('CountryDirector', 'manage')).toEqual([]);
    expect(added('Admin', '')).toEqual([]);
    expect(added('Admin', 'anything')).toEqual([]);
    expect(readsTotals('CCEO')).toBe(false);
  });
});

describe('country totals', () => {
  it('never show a country that has sent nothing as zero', () => {
    const [none, some] = totalsRows({
      countries: [
        { code: 'RW', name: 'Rwanda', state: 'live' },
        { code: 'KE', name: 'Kenya', state: 'paused', day: '2026-12-26', figures: { currency: 'KES', fy: 'FY27', schools: 1200, coreSchools: 3, learners: 9, staff: 2, activitiesDone: 1, activitiesPlanned: 4, ssaConfirmed: 0, moneySpent: 45000 } },
      ],
    });
    expect(none!.cells!.slice(1, 4).map((c) => c.text)).toEqual(['Open', 'Not sent yet', '—']);
    expect(some!.cells!.map((c) => c.text)).toEqual(['Kenya', 'Paused', '26 Dec 2026', 'FY27', '1,200', '3', '9', '2', '1 of 4', '0', '—', 'KES 45,000']);
    expect(onboardingState('failed')).toEqual({ label: 'Stopped', tone: 'danger' });
  });
});

describe('the country this copy serves', () => {
  it('is Uganda unless its settings say otherwise', () => {
    const was = process.env.EDIFY_COUNTRY;
    delete process.env.EDIFY_COUNTRY;
    expect(home()).toEqual(UGANDA);
    expect(isUganda()).toBe(true);
    expect(homeAttribute()).toBeUndefined();
    if (was !== undefined) process.env.EDIFY_COUNTRY = was;
  });
});
