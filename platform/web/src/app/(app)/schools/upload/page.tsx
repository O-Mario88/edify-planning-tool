import { FeedPage } from '@/components/page/FeedPage';
import { pageQuery } from '@/lib/feedPage';

type Search = Promise<Record<string, string | string[] | undefined>>;

/* The school register upload is a page of its own, not a school called "upload". */
export default async function SchoolUploadRoute({ searchParams }: { searchParams: Search }) {
  return <FeedPage path="/schools/upload" alsoAs={['/schools/upload/']} query={pageQuery(await searchParams)} />;
}
