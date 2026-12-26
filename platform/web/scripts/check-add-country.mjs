/*
 * A platform administrator adds a country in a real browser, and its first
 * administrator signs in there. Run by the full run of the countries' copies
 * (backend/internal/countryhost, EDIFY_TEST_WEB) or by hand:
 *   node scripts/check-add-country.mjs <front door> <email> <password> [folder for pictures]
 * It uses made-up places and people, and only on this machine.
 */
import { chromium } from '@playwright/test';

const [door, email, password, pictures] = process.argv.slice(2);
if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(door ?? '')) throw new Error('This check runs on this machine only.');

const say = (words) => console.log(words);
const must = (is, words) => {
  if (!is) throw new Error(words);
  say(`ok: ${words}`);
};

const browser = await chromium.launch({ executablePath: process.env.EDIFY_TEST_CHROMIUM || undefined });
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
const page = await context.newPage();
page.setDefaultTimeout(20_000);
const problems = [];
page.on('pageerror', (error) => problems.push(`${page.url()}: ${error.message}`));
page.on('console', (message) => {
  if (message.type() === 'error' && !/Failed to load resource/.test(message.text())) problems.push(`${page.url()}: ${message.text()}`);
});
let shot = 0;
// Back to a computer's screen, and settled there: a page opened while the
// server still remembers a phone is drawn again under whatever is being typed.
const wide = async () => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.waitForFunction(() => !document.cookie.includes('edify_view=phone'));
  await page.waitForTimeout(500); // the page draws itself again for the new width
};
const picture = async (name) => {
  if (!pictures) return;
  for (const [size, width] of [['wide', 1280], ['phone', 390]]) {
    await page.setViewportSize({ width, height: 900 });
    await page.screenshot({ path: `${pictures}/${String(++shot).padStart(2, '0')}-${name}-${size}.png`, fullPage: true });
  }
  await wide();
};
const signIn = async (who, secret) => {
  for (let tries = 1; ; tries++) {
    await page.getByLabel('Email address').fill(who);
    await page.getByLabel('Password', { exact: true }).fill(secret);
    await Promise.all([page.waitForNavigation(), page.getByRole('button', { name: 'Access workspace' }).click()]);
    const error = new URL(page.url()).searchParams.get('error');
    if (new URL(page.url()).pathname !== '/login' && !error) return;
    // The full run signs many people in from this one address.
    if (error !== 'throttled' || tries === 20) throw new Error(`${who} could not sign in: ${error}`);
    await page.waitForTimeout(3000);
  }
};
const noSidewaysScroll = async (name) => {
  await page.setViewportSize({ width: 390, height: 844 });
  must(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), `${name} fits a phone`);
  await wide();
};

try {
  await page.goto(`${door}/login`);
  await signIn(email, password);
  await page.goto(`${door}/countries`);
  await page.getByRole('heading', { name: 'Countries on Edify' }).waitFor();
  await picture('countries');
  await noSidewaysScroll('the list of countries');

  await page.getByRole('link', { name: 'Add a country' }).click();
  await page.getByRole('combobox', { name: 'Country', exact: true }).selectOption('TZ');
  must((await page.getByLabel('Currency').inputValue()) === 'TZS', 'choosing Tanzania fills in its currency');
  must((await page.getByLabel('Time Zone').inputValue()) === 'Africa/Dar_es_Salaam', 'and its time zone');
  must((await page.getByLabel('Level 3').inputValue()) === 'Ward', 'and what its places are called');

  await page.getByText('Region: 31, District: 170, Ward: 3,643.').waitFor();
  say('ok: and every region, district and ward');
  await page.getByRole('button', { name: 'districts in Kilimanjaro' }).click();
  await picture('places-filled-in');
  await noSidewaysScroll('the filled-in places');
  await page.getByRole('button', { name: 'Clear the list' }).click();
  await page.getByRole('button', { name: 'Put it back' }).click();
  await page.getByText('Region: 31, District: 170, Ward: 3,643.').waitFor();
  await page.getByRole('button', { name: 'Clear the list' }).click();
  say('ok: the list can be cleared, and put back');

  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.getByText('Add at least one region and one district.').waitFor();
  say('ok: missing places are asked for');
  await page.getByRole('button', { name: 'Add region' }).click();
  const box = (name) => page.getByRole('textbox', { name, exact: true });
  await box('Region 1').pressSequentially('Arusha');
  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.getByText('Add at least one district in Arusha.').waitFor();
  await page.getByRole('button', { name: 'Add district in Arusha' }).click();
  must(await box('District 1 in Arusha').evaluate((el) => el === document.activeElement), 'a new box is ready to type in');
  await page.keyboard.type('Meru');
  await page.keyboard.press('Enter');
  await page.keyboard.type('Karatuu');
  must((await box('District 2 in Arusha').inputValue()) === 'Karatuu', 'Enter goes on to the next district');
  await box('District 2 in Arusha').fill('Karatu');
  await page.getByRole('button', { name: 'wards in Meru' }).click();
  await page.getByRole('button', { name: 'Add ward in Meru' }).click();
  await page.keyboard.type('Usa River');
  await page.getByText('Region: 1, District: 2, Ward: 1.').waitFor();
  await picture('typed-places');
  await noSidewaysScroll('the places typed four levels deep');
  await page.getByRole('button', { name: 'Remove Meru' }).click();
  await page.getByText('Region: 1, District: 1.').waitFor();
  await page.getByRole('button', { name: 'Put it back' }).click();
  await page.getByText('Region: 1, District: 2, Ward: 1.').waitFor();
  say('ok: a place removed by mistake is put back with what was in it');
  const file = page.locator('#places-file');
  await file.setInputFiles({ name: 'places.csv', mimeType: 'text/csv', buffer: Buffer.from('Town,Street\nArusha,Main\n') });
  await page.getByText(/first line must name the columns/).waitFor();
  say('ok: a file with the wrong columns is refused in plain words');
  await file.setInputFiles({ name: 'places.csv', mimeType: 'text/csv', buffer: Buffer.from('Region,District,Ward,Village\nArusha,Meru,Usa River,Magadirisho\nArusha,Karatu,Karatu,\nMwanza,Ilemela,Buswelu,\n') });
  await page.getByText('Region: 2, District: 3, Ward: 3, Village: 1.').waitFor();
  say('ok: a file adds to what was typed and repeats nothing');
  await page.getByLabel(/near the head office/).fill('Nowhere');
  await page.getByLabel('Full Name').fill('Amina Juma');
  await page.getByLabel('Email Address').fill('amina@tz.test');
  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.getByText('“Nowhere” is not one of the places above.').waitFor();
  say('ok: a district that was not added is refused');
  await page.getByLabel(/near the head office/).fill('meru');
  await picture('add-country');
  await noSidewaysScroll('the page that adds one');
  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.waitForURL(/\/countries(#|$)/);
  const row = page.locator('[data-country-row=TZ]');
  await row.waitFor();
  await picture('being-set-up');
  const link = row.getByLabel('Invitation link for Tanzania');
  await link.waitFor({ timeout: 180_000 });
  must(await row.getByText('Ready, not open').isVisible(), 'Tanzania is ready without the page being loaded again');
  const invitation = await link.inputValue();
  must(invitation.startsWith(`${door}/c/TZ/set-password?token=`), 'its invitation carries the country');
  await picture('ready');

  await row.getByRole('button', { name: 'Open Tanzania' }).click();
  await row.getByRole('button', { name: 'Open Tanzania to its people' }).click();
  await row.getByText('Say how the country’s data law is met').waitFor();
  await row.getByLabel(/data protection law/).fill('A made-up certificate, for this test only.');
  await row.getByRole('button', { name: 'Open Tanzania to its people' }).click();
  await row.getByText('Open', { exact: true }).waitFor();
  say('ok: Tanzania is open');

  await page.goto(`${door}/country-totals`);
  await page.getByRole('heading', { name: 'Country Totals' }).waitFor();
  must(await page.getByText('Tanzania').first().isVisible(), 'the totals list Tanzania');
  await picture('totals');

  await page.goto(invitation);
  await page.getByText('Welcome, Amina Juma').waitFor();
  await picture('choose-password');
  await page.getByLabel('New password', { exact: true }).fill('short');
  await page.getByLabel('Confirm new password').fill(password);
  await page.getByLabel('New password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Set password' }).click();
  await page.getByText('Your password is set.').waitFor();
  await signIn('amina@tz.test', password);
  must((await page.evaluate(() => document.documentElement.dataset.country)).includes('"code":"TZ"'), 'Amina is in Tanzania’s copy');
  for (const path of ['/home', '/dashboard', '/schools', '/country-map', '/calendar', '/my-plan/smart-route', '/countries', '/cost-settings', '/admin-panel/users', '/admin-panel/region-district-setup']) {
    const answer = await page.goto(`${door}${path}`);
    const words = await page.locator('body').innerText();
    const found = ['Uganda', 'UGX', 'Kampala'].filter((word) => words.includes(word));
    must(answer.status() < 500 && found.length === 0, `Tanzania’s ${path} opens and says nothing of Uganda${found.length ? ` (${found})` : ''}`);
    if (['/country-map', '/home', '/admin-panel/region-district-setup'].includes(path)) await picture(`tz${path.replaceAll('/', '-')}`);
  }
  await page.goto(`${door}/admin-panel/region-district-setup`);
  await page.getByLabel('Region name').fill('Dodoma');
  await page.getByRole('button', { name: 'Add region' }).click();
  await page.getByRole('row', { name: /Dodoma None yet/ }).waitFor();
  must(await page.getByRole('row', { name: /Arusha Meru Usa River/ }).isVisible(), 'and sees every place with its menu');
  await picture('places-after-opening');
  say('ok: the country’s administrator adds a region after it opens');

  // Schools are uploaded for a chosen country, and only this one's are taken.
  const schoolFile = (district) => ({ name: 'schools.csv', mimeType: 'text/csv', buffer: Buffer.from(`School ID,School Name,District\nTZ-1,Mlimani School,${district}\n`) });
  const upload = async (country, district) => {
    await page.goto(`${door}/schools/upload`);
    await page.getByLabel(/^Country/).selectOption({ label: country });
    await page.getByLabel(/^School file/).setInputFiles(schoolFile(district));
    await page.getByRole('button', { name: 'Upload and preview' }).click();
  };
  await upload('Uganda', 'Gulu');
  await page.getByText(/only Tanzania's schools can be uploaded here/).first().waitFor();
  await upload('Tanzania', 'Nakuru');
  await page.getByText(/None of its places are in Tanzania \(Nakuru\)/).first().waitFor();
  await picture('schools-rejected');
  await upload('Tanzania', 'Meru');
  await page.getByText('Mlimani School').first().waitFor();
  await picture('schools-preview');
  say('ok: a school file is taken for the chosen country only');
  must(!(await page.getByRole('link', { name: 'Add a country' }).count()), 'a country’s own administrator is not offered to add countries');

  await page.goto(invitation);
  await page.getByText('This invitation has been used.').waitFor();
  say('ok: the invitation works once');
  await page.goto(`${door}/door/choose?next=/login`);
  await page.getByRole('link', { name: 'Uganda' }).click();
  await signIn(email, password);
  await page.goto(`${door}/countries`);
  await page.getByRole('heading', { name: 'Countries on Edify' }).waitFor();
  must(!(await page.evaluate(() => document.documentElement.dataset.country)), 'and the platform administrator is back in Uganda’s');

  // A country with nothing typed: its whole ready-made list goes in.
  await page.getByRole('link', { name: 'Add a country' }).click();
  await page.getByRole('combobox', { name: 'Country', exact: true }).selectOption('BI');
  await page.getByText('Province: 5, Commune: 42, Zone: 451, Colline: 3,046.').waitFor();
  await page.getByLabel('Full Name').fill('Aline Niyonzima');
  await page.getByLabel('Email Address').fill('aline@bi.test');
  await page.getByRole('button', { name: 'Add Burundi' }).click();
  await page.waitForURL(/\/countries(#|$)/);
  await page.locator('[data-country-row=BI]').getByText('Ready, not open').waitFor({ timeout: 180_000 });
  say('ok: Burundi is made from its ready-made list of 3,046 collines');
  must(problems.length === 0, `no page reported an error${problems.length ? `: ${problems.join(' | ')}` : ''}`);
} catch (error) {
  await page.screenshot({ path: `${pictures ?? '/tmp'}/failed.png`, fullPage: true }).catch(() => {});
  // What the page said instead is most of the answer.
  const words = await page.locator('body').innerText({ timeout: 2_000 }).catch(() => '');
  say(`at ${page.url()}\n${error.message}\nthe page read: ${words.slice(0, 600)}\n${problems.join('\n')}`);
  process.exitCode = 1;
} finally {
  await browser.close();
}
