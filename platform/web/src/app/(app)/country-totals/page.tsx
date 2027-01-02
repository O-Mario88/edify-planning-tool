import { create } from '@bufbuild/protobuf';
import type { Metadata } from 'next';

import { CountryFrame, Note } from '@/components/countries/CountryFrame';
import { FeedTable } from '@/components/page/FeedTable';
import { PageTableSchema } from '@/gen/edify/screens/v1/page_pb';
import { accessToken } from '@/lib/auth';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { COUNTRY_TOTALS_PATH, totalsRows } from '@/lib/onboarding';
import type { CountryTotals } from '@/lib/onboarding';

export const metadata: Metadata = { title: 'Country totals - Edify Command Center' };

const HEADER = {
  title: 'Country Totals',
  description: 'Every country side by side, from the figures each one sends. No names of schools or people leave a country.',
};

/*
 * The region's view across separate databases (docs/migration/203): each
 * copy sends its own counts, and nothing else, to the front door.
 */
export default async function CountryTotalsPage() {
  let totals: CountryTotals;
  try {
    totals = await gatewayJson<CountryTotals>('/api/v1/country-totals', await accessToken());
  } catch (error) {
    if (!(error instanceof GatewayHttpError)) throw error;
    return <CountryFrame header={HEADER}><Note>{error.message}</Note></CountryFrame>;
  }
  const table = create(PageTableSchema, {
    title: 'Countries', count: String(totals.countries.length), emptyMessage: 'No country has sent its totals yet.',
    columns: ['Country', 'State', 'As Of', 'Year', 'Schools', 'Core', 'Learners', 'Staff', 'Activities Done', 'SSA Confirmed', 'Average SSA', 'Money Spent'].map((label) => ({ label })),
    rows: totalsRows(totals),
  });
  return (
    <CountryFrame header={HEADER}>
      <FeedTable table={table} pagePath={COUNTRY_TOTALS_PATH} drawerHref="" selectable={false} />
      <Note>Money is in each country’s own currency, so it is not added up across countries.</Note>
    </CountryFrame>
  );
}
