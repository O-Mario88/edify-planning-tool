import type { Metadata } from 'next';

import { AdminOnly, CountryFrame, Note, readReader } from '@/components/countries/CountryFrame';
import { OnboardedCountries } from '@/components/countries/OnboardedCountries';
import { FeedTable } from '@/components/page/FeedTable';
import { CountryService } from '@/gen/edify/countries/v1/countries_pb';
import { accessToken, asReader } from '@/lib/auth';
import { COUNTRIES_PATH, countriesTable } from '@/lib/countryAdmin';
import { gatewayClient, isUnavailable, messageOf } from '@/lib/gateway';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { home } from '@/lib/home';
import { countriesHere } from '@/lib/onboarding';
import type { OnboardingList } from '@/lib/onboarding';

export const metadata: Metadata = { title: 'Countries - Edify Command Center' };

const HEADER = {
  title: 'Countries',
  description: 'The countries Edify Global serves, each with its state and the settings in force today.',
};

/*
 * Countries (docs/migration/203): where a platform administrator adds a
 * country and opens it, each in a copy of its own. Below them is this copy's
 * own register (docs/migration/80 §11), from the gateway's CountryService.
 */
export default async function CountriesPage() {
  const reader = await readReader();
  if (!reader.isAdmin) return <AdminOnly />;
  let answer;
  let refused = '';
  try {
    answer = await asReader((token) => gatewayClient(CountryService, token).listCountries({}));
  } catch (error) {
    if (!isUnavailable(error)) throw error;
    refused = messageOf(error, 'The country registry cannot be reached just now.');
  }
  const manages = countriesHere() === 'manage';
  let onboarding: OnboardingList | null = null;
  let away = '';
  if (manages) {
    try {
      onboarding = await gatewayJson<OnboardingList>('/api/v1/onboarding', await accessToken());
    } catch (error) {
      if (!(error instanceof GatewayHttpError)) throw error;
      away = error.message;
    }
  }
  return (
    <CountryFrame header={HEADER} tab="countries">
      {onboarding ? <OnboardedCountries initial={onboarding} /> : away ? <Note>{away}</Note> : null}
      {answer ? <FeedTable table={countriesTable(answer.countries)} pagePath={COUNTRIES_PATH} drawerHref="" selectable={false} /> : <Note>{refused}</Note>}
      <Note>
        {manages
          ? `This register is kept inside ${home().name}’s own copy, from before each country had its own. Add and open countries above.`
          : 'A country that is not Active serves no one: its settings and memberships are prepared here and take effect only once it is approved and activated.'}
      </Note>
    </CountryFrame>
  );
}
