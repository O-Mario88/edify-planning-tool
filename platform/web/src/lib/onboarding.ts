/*
 * Adding a country from the app: what the form holds, what it fills in once
 * a country is chosen, and the words for how far a new country has come. The
 * gateway checks everything again (internal/countrybuild).
 */
import { create } from '@bufbuild/protobuf';
import type { MessageInitShape } from '@bufbuild/protobuf';

import { besidePage } from './menu';
import { NavItemSchema } from '@/gen/edify/screens/v1/navigation_pb';
import type { NavItem, NavSection } from '@/gen/edify/screens/v1/navigation_pb';
import type { PageRowSchema } from '@/gen/edify/screens/v1/page_pb';

import type { HomeCountry } from './home';

export const ADD_COUNTRY_PATH = '/countries/add';
export const COUNTRY_TOTALS_PATH = '/country-totals';

export interface CountryFact {
  readonly code: string;
  readonly name: string;
  readonly currency: string;
  readonly minorUnits: number;
  readonly zones: readonly string[];
  readonly dial: string;
  readonly languages: readonly string[];
  /** South, north, west, east. */
  readonly bounds: readonly number[];
}

export interface Levels {
  readonly region: string;
  readonly district: string;
  readonly subCounty: string;
  readonly parish: string;
}

export interface Place {
  readonly region: string;
  readonly district: string;
  readonly subCounty?: string;
  readonly parish?: string;
}

export interface PlacesRead {
  readonly places: readonly Place[];
  readonly count: { readonly regions: number; readonly districts: number; readonly subCounties: number; readonly parishes: number };
}

export interface OnboardedCountry {
  readonly code: string;
  readonly name: string;
  readonly state: string;
  readonly place: string;
  readonly settings: HomeCountry;
  readonly step: string;
  readonly problem: string;
  readonly invitation: string;
  readonly existing: boolean;
  readonly requestedAt: string;
  readonly liveAt?: string;
}

export interface HostingPlace {
  readonly name: string;
  readonly label: string;
  readonly up: boolean;
}

export interface OnboardingList {
  readonly countries: readonly OnboardedCountry[];
  readonly places: readonly HostingPlace[];
}

export interface CountryForm {
  readonly code: string;
  readonly name: string;
  readonly currency: string;
  readonly minorUnits: number;
  readonly timeZone: string;
  readonly dialCode: string;
  readonly south: string;
  readonly north: string;
  readonly west: string;
  readonly east: string;
  readonly language: string;
  readonly languages: string;
  readonly levels: Levels;
  readonly headOffice: string;
  readonly adminName: string;
  readonly adminEmail: string;
  readonly place: string;
}

const LEVELS: Readonly<Record<string, readonly [string, string, string, string]>> = {
  // The countries with a ready-made list (placeLists.ts) have its levels.
  BI: ['Province', 'Commune', 'Zone', 'Colline'],
  CD: ['Province', 'Territory or city', 'Sector or chiefdom', 'Groupement'],
  DJ: ['Region', 'Sub-prefecture', '', ''],
  ER: ['Region', 'Sub-region', '', ''],
  ET: ['Region', 'Zone', 'Woreda', 'Kebele'],
  KE: ['Region', 'County', 'Sub-county', 'Ward'],
  RW: ['Province', 'District', 'Sector', 'Cell'],
  SO: ['Region', 'District', '', ''],
  SS: ['State', 'County', 'Payam', 'Boma'],
  TZ: ['Region', 'District', 'Ward', 'Village'],
  GH: ['Region', 'District', 'Sub-district', 'Community'],
  MW: ['Region', 'District', 'Traditional Authority', 'Village'],
  ZM: ['Province', 'District', 'Constituency', 'Ward'],
};

/** What is filled in for a country, all of it open to change. */
export function formFor(fact: CountryFact, before: Pick<CountryForm, 'adminName' | 'adminEmail' | 'place'>): CountryForm {
  const [region, district, subCounty, parish] = LEVELS[fact.code] ?? ['Region', 'District', 'Sub-county', 'Parish'];
  const [south, north, west, east] = fact.bounds.map(String) as [string, string, string, string];
  // The app's own words are in English, so it is offered everywhere.
  const languages = fact.languages.includes('en') ? fact.languages : [...fact.languages, 'en'];
  return {
    code: fact.code, name: fact.name, currency: fact.currency, minorUnits: fact.minorUnits, timeZone: fact.zones[0] ?? '', dialCode: fact.dial,
    south, north, west, east, language: 'en', languages: languages.join(', '), levels: { region, district, subCounty, parish }, headOffice: '',
    adminName: before.adminName, adminEmail: before.adminEmail, place: before.place,
  };
}

const list = (text: string) => text.split(',').map((part) => part.trim()).filter(Boolean);

/** The gateway's request, or what to correct and where. */
export function specOf(form: CountryForm, places: readonly Place[]): { spec: unknown; place: string } | { field: string; problem: string } {
  const no = (field: string, problem: string) => ({ field, problem });
  if (!form.code) return no('code', 'Choose the country.');
  if (!form.name.trim()) return no('name', 'Enter the country’s name.');
  if (!/^[A-Za-z]{3}$/.test(form.currency.trim())) return no('currency', 'Enter the currency’s three-letter code, such as KES.');
  if (!form.timeZone.trim()) return no('timeZone', 'Choose the time zone.');
  if (!/^\+?\d{1,4}$/.test(form.dialCode.trim())) return no('dialCode', 'Enter the telephone code in digits, such as 254.');
  const bounds = { minLat: Number(form.south), maxLat: Number(form.north), minLng: Number(form.west), maxLng: Number(form.east) };
  const typed = [form.south, form.north, form.west, form.east].every((v) => v.trim() !== '');
  if (!typed || Object.values(bounds).some(Number.isNaN) || bounds.minLat >= bounds.maxLat || bounds.minLng >= bounds.maxLng) {
    return no('south', 'The map limits must be numbers, with south below north and west below east.');
  }
  if (!form.levels.region.trim() || !form.levels.district.trim()) return no('region', 'Name the first two levels.');
  if (places.length === 0) return no('places', `Add at least one ${form.levels.district.trim().toLowerCase()}.`);
  const districts = new Map(places.map((p) => [p.district.toLowerCase(), p.district]));
  const headOfficeDistricts: string[] = [];
  for (const name of list(form.headOffice)) {
    const known = districts.get(name.toLowerCase());
    if (!known) return no('headOffice', `“${name}” is not one of the places above.`);
    headOfficeDistricts.push(known);
  }
  if (!form.adminName.trim()) return no('adminName', 'Enter the first administrator’s name.');
  if (!/^\S+@\S+\.\S+$/.test(form.adminEmail.trim())) return no('adminEmail', 'Enter the first administrator’s email address.');
  if (!form.place) return no('place', 'Choose where the country runs.');
  return {
    spec: {
      settings: {
        code: form.code, name: form.name.trim(), currency: form.currency.trim().toUpperCase(), timeZone: form.timeZone.trim(),
        dialCode: form.dialCode.trim().replace(/^\+/, ''), bounds, headOfficeDistricts,
      },
      minorUnits: form.minorUnits, language: form.language, languages: [...new Set([form.language, ...list(form.languages)])],
      levels: form.levels, places, firstAdmin: { name: form.adminName.trim(), email: form.adminEmail.trim().toLowerCase() },
    },
    place: form.place,
  };
}

/** A file to fill in, with the country's own words for its levels. */
export function placesTemplate(levels: Levels): string {
  const cell = (text: string) => (/[",\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text);
  return `﻿${[levels.region, levels.district, levels.subCounty, levels.parish].filter((l) => l.trim()).map(cell).join(',')}\r\n`;
}

const STATES: Readonly<Record<string, { label: string; tone: string }>> = {
  requested: { label: 'Waiting to start', tone: 'info' },
  building: { label: 'Being set up', tone: 'info' },
  ready: { label: 'Ready, not open', tone: 'warning' },
  live: { label: 'Open', tone: 'success' },
  paused: { label: 'Paused', tone: 'warning' },
  failed: { label: 'Stopped', tone: 'danger' },
};

export function onboardingState(state: string): { label: string; tone: string } {
  return STATES[state] ?? { label: state, tone: 'neutral' };
}

/** Whether something is still going on, so the list is read again shortly. */
export function isMoving(countries: readonly OnboardedCountry[]): boolean {
  return countries.some((c) => c.state === 'requested' || c.state === 'building');
}

/*
 * Whether this copy is joined to the other countries: EDIFY_COUNTRIES is
 * "manage" in the copy that adds countries and "totals" in the others. With
 * neither (a copy that stands alone) nothing about them is shown.
 */
export type CountriesHere = 'manage' | 'totals' | '';

export function countriesHere(raw = process.env.EDIFY_COUNTRIES): CountriesHere {
  return raw === 'manage' || raw === 'totals' ? raw : '';
}

const REGIONAL = new Set(['RegionalVicePresident', 'HumanResources', 'RegionalProgramLead', 'BusinessTransformationOfficer', 'RegionalEducationTechnologyLead', 'OnlineTrainingCoordinator']);

/** Who reads every country's totals (country.IsRegional and Admin): the gateway decides. */
export function readsTotals(role: string): boolean {
  return role === 'Admin' || REGIONAL.has(role);
}

/** lucide "globe", as the sidebar draws icons. */
const GLOBE =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' +
  '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/></svg>';

/** The sidebar with Countries for an Admin and Country Totals for the region. */
export function withCountries(sections: NavSection[], role: string, here: CountriesHere): NavSection[] {
  const items: NavItem[] = [];
  const add = (label: string, url: string, pageKey: string) => {
    if (!sections.some((section) => section.items.some((item) => item.url === url))) items.push(create(NavItemSchema, { label, url, pageKey, iconSvg: GLOBE, native: true }));
  };
  if (here === 'manage' && role === 'Admin') add('Countries', '/countries', 'countries');
  if (here && readsTotals(role)) add('Country Totals', COUNTRY_TOTALS_PATH, 'country_totals');
  // A menu of a few entries keeps the totals among its countries' pages.
  const totals = items.length === 1 ? items[0] : undefined;
  const beside = totals ? besidePage(sections, '/country-map', totals) : null;
  if (beside) return beside;
  const last = sections.at(-1);
  return last && items.length > 0 ? [...sections.slice(0, -1), { ...last, items: [...last.items, ...items] }] : sections;
}

/** The countries page, at one country. */
export function countriesHref(code: string): string {
  return `/countries#country-${code}`;
}

export interface CountryTotals {
  readonly countries: readonly {
    readonly code: string;
    readonly name: string;
    readonly state: string;
    readonly day?: string;
    readonly figures?: {
      readonly currency: string;
      readonly fy: string;
      readonly schools: number;
      readonly coreSchools: number;
      readonly learners: number;
      readonly staff: number;
      readonly activitiesDone: number;
      readonly activitiesPlanned: number;
      readonly ssaConfirmed: number;
      readonly ssaAverageTenths?: number;
      readonly moneySpent: number;
    };
  }[];
}

const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' });

/** A country that has sent nothing says so: it is never shown as zero. */
export function totalsRows(totals: CountryTotals): MessageInitShape<typeof PageRowSchema>[] {
  const n = (value: number) => value.toLocaleString('en-US');
  return totals.countries.map((c) => {
    const state = onboardingState(c.state);
    const f = c.figures;
    const figures = f
      ? [c.day ? DAY.format(new Date(c.day)) : '—', f.fy, n(f.schools), n(f.coreSchools), n(f.learners), n(f.staff), `${n(f.activitiesDone)} of ${n(f.activitiesPlanned)}`,
          n(f.ssaConfirmed), f.ssaAverageTenths === undefined ? '—' : (f.ssaAverageTenths / 10).toFixed(1), `${f.currency} ${n(f.moneySpent)}`]
      : ['Not sent yet', ...Array<string>(9).fill('—')];
    return { cells: [{ text: c.name, strong: true }, { text: state.label, badge: true, tone: state.tone }, ...figures.map((text) => ({ text }))] };
  });
}
