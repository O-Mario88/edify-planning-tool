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
const picture = async (name) => {
  if (!pictures) return;
  for (const [size, width] of [['wide', 1280], ['phone', 390]]) {
    await page.setViewportSize({ width, height: 900 });
    await page.screenshot({ path: `${pictures}/${String(++shot).padStart(2, '0')}-${name}-${size}.png`, fullPage: true });
  }
  await page.setViewportSize({ width: 1280, height: 900 });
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
  await page.setViewportSize({ width: 1280, height: 900 });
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

  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.getByText('Choose the file that lists every district.').waitFor();
  say('ok: a missing file is asked for');
  const file = page.locator('#places-file');
  await file.setInputFiles({ name: 'places.csv', mimeType: 'text/csv', buffer: Buffer.from('Town,Street\nArusha,Main\n') });
  await page.getByText(/first line must name the columns/).waitFor();
  say('ok: a file with the wrong columns is refused in plain words');
  await file.setInputFiles({ name: 'places.csv', mimeType: 'text/csv', buffer: Buffer.from('Region,District,Ward,Village\nArusha,Meru,Usa River,Magadirisho\nArusha,Karatu,Karatu,\nMwanza,Ilemela,Buswelu,\n') });
  await page.getByText('Region: 2, District: 3, Ward: 3, Village: 1').waitFor();
  await page.getByLabel(/near the head office/).fill('Nowhere');
  await page.getByLabel('Full Name').fill('Amina Juma');
  await page.getByLabel('Email Address').fill('amina@tz.test');
  await page.getByRole('button', { name: 'Add Tanzania' }).click();
  await page.getByText('“Nowhere” is not in the file.').waitFor();
  say('ok: a district that is not in the file is refused');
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
  for (const path of ['/home', '/dashboard', '/schools', '/country-map', '/calendar', '/my-plan/smart-route', '/countries', '/cost-settings', '/admin-panel/users']) {
    const answer = await page.goto(`${door}${path}`);
    const words = await page.locator('body').innerText();
    const found = ['Uganda', 'UGX', 'Kampala'].filter((word) => words.includes(word));
    must(answer.status() < 500 && found.length === 0, `Tanzania’s ${path} opens and says nothing of Uganda${found.length ? ` (${found})` : ''}`);
    if (path === '/country-map' || path === '/home') await picture(`tz${path.replaceAll('/', '-')}`);
  }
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
  must(problems.length === 0, `no page reported an error${problems.length ? `: ${problems.join(' | ')}` : ''}`);
} catch (error) {
  await page.screenshot({ path: `${pictures ?? '/tmp'}/failed.png`, fullPage: true }).catch(() => {});
  say(`at ${page.url()}\n${error.message}\n${problems.join('\n')}`);
  process.exitCode = 1;
} finally {
  await browser.close();
}
