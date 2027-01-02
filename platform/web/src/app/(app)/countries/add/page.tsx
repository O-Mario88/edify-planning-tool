import type { Metadata } from 'next';

import { AddCountry } from '@/components/countries/AddCountry';
import { AdminOnly, CountryFrame, Note, readReader } from '@/components/countries/CountryFrame';
import FACTS from '@/lib/countryFacts.json';
import { accessToken } from '@/lib/auth';
import { COUNTRIES_PATH } from '@/lib/countryAdmin';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import type { OnboardingList } from '@/lib/onboarding';

export const metadata: Metadata = { title: 'Add a country - Edify Command Center' };

const HEADER = {
  title: 'Add a Country',
  description: 'Give a new country its own database and its own copy of the app.',
  backLabel: 'Countries',
  backHref: COUNTRIES_PATH,
};

export default async function AddCountryPage() {
  const reader = await readReader();
  if (!reader.isAdmin) return <AdminOnly />;
  let list: OnboardingList;
  try {
    list = await gatewayJson<OnboardingList>('/api/v1/onboarding', await accessToken());
  } catch (error) {
    if (!(error instanceof GatewayHttpError)) throw error;
    return <CountryFrame header={HEADER}><Note>{error.message}</Note></CountryFrame>;
  }
  return (
    <CountryFrame header={HEADER}>
      <AddCountry facts={FACTS} taken={list.countries.map((c) => c.code)} places={list.places} />
    </CountryFrame>
  );
}
