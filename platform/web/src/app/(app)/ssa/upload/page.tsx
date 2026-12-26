import { FeedPage } from '@/components/page/FeedPage';
import { SsaUploadCenterView } from '@/components/pages/SsaUploadCenterView';
import { pageQuery } from '@/lib/feedPage';

type Search = Promise<Record<string, string | string[] | undefined>>;

/* Upload SSA Scores; ?tab=planned-activities is the activity completion sheet. */
export default async function SsaUploadPage({ searchParams }: { searchParams: Search }) {
  const query = pageQuery(await searchParams);
  if (query.tab === 'planned-activities') return <SsaUploadCenterView />;
  return <FeedPage path="/ssa/upload/" query={query} />;
}
