/*
 * Makes src/lib/countryFacts.json: what "Add a country" fills in once a
 * country is chosen. An administrator can change every value.
 *
 * Run it only to renew the list, from an empty folder that has the packages:
 *   npm i countries-list@3.4.1 world-atlas@2.0.2 topojson-client@3.1.0 i18n-iso-countries@7.14.0
 *   node <this file> /usr/share/zoneinfo/zone.tab <web>/src/lib/countryFacts.json
 *
 * Names, currencies, languages and telephone codes: countries-list (MIT).
 * Outlines: world-atlas (Natural Earth, public domain). Time zones: the IANA
 * zone table (public domain).
 */
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const require = createRequire(path.join(process.cwd(), 'package.json'));
const { countries } = require('countries-list');
const { feature } = require('topojson-client');
const iso = require('i18n-iso-countries');
const atlas = require('world-atlas/countries-10m.json');

const [zoneTab, out] = process.argv.slice(2);
const zones = {};
for (const line of fs.readFileSync(zoneTab, 'utf8').split('\n')) {
  if (line.startsWith('#') || !line.trim()) continue;
  const [code, , zone] = line.split('\t');
  (zones[code] ??= []).push(zone);
}

/** A little over 20 km beyond the outline, so a school on the border is inside. */
const MARGIN = 0.2;
const bounds = {};
for (const country of feature(atlas, atlas.objects.countries).features) {
  const code = iso.numericToAlpha2(country.id);
  if (!code) continue;
  const box = [90, -90, 180, -180];
  const walk = (at) => {
    if (typeof at[0] !== 'number') return at.forEach(walk);
    box[0] = Math.min(box[0], at[1]);
    box[1] = Math.max(box[1], at[1]);
    box[2] = Math.min(box[2], at[0]);
    box[3] = Math.max(box[3], at[0]);
  };
  walk(country.geometry.coordinates);
  const low = (n) => Math.floor((n - MARGIN) * 10) / 10;
  const high = (n) => Math.ceil((n + MARGIN) * 10) / 10;
  bounds[code] = [Math.max(low(box[0]), -90), Math.min(high(box[1]), 90), Math.max(low(box[2]), -180), Math.min(high(box[3]), 180)];
}

const facts = [];
for (const [code, c] of Object.entries(countries)) {
  const currency = c.currency[0];
  if (!currency || !zones[code] || !bounds[code] || !c.phone[0]) continue;
  const digits = new Intl.NumberFormat('en', { style: 'currency', currency }).resolvedOptions().maximumFractionDigits;
  facts.push({ code, name: c.name, currency, minorUnits: digits, zones: zones[code], dial: String(c.phone[0]), languages: c.languages, bounds: bounds[code] });
}
facts.sort((a, b) => a.name.localeCompare(b.name, 'en'));
fs.writeFileSync(out, `[\n${facts.map((f) => JSON.stringify(f)).join(',\n')}\n]\n`);
console.log(`${facts.length} countries`);
