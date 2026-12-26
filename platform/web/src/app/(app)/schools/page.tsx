import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { SchoolDirectoryScreenService } from '@/gen/edify/screens/v1/school_directory_pb';
import { Card } from '@/components/blocks/Card';
import { FilterBar } from '@/components/blocks/FilterBar';
import { PageHeader } from '@/components/blocks/PageHeader';
import { Pager } from '@/components/blocks/Pager';
import { TabRail } from '@/components/blocks/TabRail';
import { DirectoryList } from '@/components/schools/DirectoryList';
import { asReader } from '@/lib/auth';
import { environment } from '@/lib/environment';
import { withDrawer } from '@/lib/feedPage';
import { gatewayClient, isNotFound } from '@/lib/gateway';
import { openable } from '@/lib/openable';
import {
  DIRECTORY_EXPORT,
  DIRECTORY_PATH,
  directoryFilters,
  directoryHeader,
  directoryPager,
  directoryQuery,
  directoryRequest,
  directoryTabs,
  directoryTotal,
  disabledFilters,
  emptyMessage,
  schoolsListed,
} from '@/lib/schoolDirectory';

export const metadata: Metadata = { title: 'School Directory - Edify Command Center' };

type Search = Promise<Record<string, string | string[] | undefined>>;

/*
 * The School Directory, drawn from the gateway's answer, which Go reads
 * (SchoolDirectoryScreenService; docs/migration/12-school-directory.md).
 */
export default async function SchoolDirectoryPage({ searchParams }: { searchParams: Search }) {
  const query = directoryQuery(await searchParams);
  const answer = await asReader(async (token) => {
    try {
      return await gatewayClient(SchoolDirectoryScreenService, token).getSchoolDirectory(directoryRequest(query));
    } catch (error) {
      if (isNotFound(error)) notFound();
      throw error;
    }
  });
  const existingWebUrl = environment().existingWebUrl;
  const open = await openable([DIRECTORY_EXPORT, '/districts/any', '/clusters/any']);
  const mayExport = open.includes(DIRECTORY_EXPORT);
  const filters = directoryFilters(answer, query);
  const disabled = disabledFilters(filters);
  const tabs = directoryTabs(answer, query);
  const pager = directoryPager(answer, query);

  const exportParams = new URLSearchParams();
  if (query.district) exportParams.set('district', query.district);
  if (query.school_type) exportParams.set('school_type', query.school_type);
  if (query.q) exportParams.set('q', query.q);
  const exportHref = exportParams.toString() ? `/exports/school_directory?${exportParams.toString()}` : '/exports/school_directory';
  const xlsxParams = new URLSearchParams(exportParams);
  xlsxParams.set('format', 'xlsx');
  const pdfParams = new URLSearchParams(exportParams);
  pdfParams.set('format', 'pdf');

  return (
    <div className="mx-auto max-w-[1500px] space-y-4 px-4 pb-5 pt-5 sm:px-6">
      <div className="space-y-2">
        <PageHeader
          header={directoryHeader(answer, mayExport)}
          hrefOf={(action) => (action.key === 'export' ? exportHref : withDrawer(DIRECTORY_PATH, '/schools/create-drawer'))}
        />
        {mayExport ? (
          <div className="flex flex-wrap items-center justify-end gap-2">
            <a
              href={`/exports/school_directory?${xlsxParams.toString()}`}
              download
              className="inline-flex items-center rounded-[9px] border border-[var(--edify-border)] bg-[var(--edify-card-surface)] px-3 py-1.5 text-[12px] font-semibold text-[var(--edify-text)] hover:border-[var(--brand-primary-border)] hover:text-[var(--brand-primary-text)]"
            >
              Export Excel (.xlsx)
            </a>
            <a
              href={`/exports/school_directory?${pdfParams.toString()}`}
              download
              className="inline-flex items-center rounded-[9px] border border-[var(--edify-border)] bg-[var(--edify-card-surface)] px-3 py-1.5 text-[12px] font-semibold text-[var(--edify-text)] hover:border-[var(--brand-primary-border)] hover:text-[var(--brand-primary-text)]"
            >
              Export PDF
            </a>
          </div>
        ) : null}
      </div>
      <FilterBar
        action={DIRECTORY_PATH}
        label="Directory filters"
        clearHref={DIRECTORY_PATH}
        hidden={filters.hidden}
        filters={filters.filters.map((filter) => ({
          name: filter.name,
          label: filter.label,
          value: filter.value,
          options: filter.options.map(({ value, label }) => ({ value, label })),
          disabled: disabled.includes(filter.name),
        }))}
      />
      <Card flush label="Schools">
        <div className="border-b border-[var(--edify-border)] px-4 py-4">
          <TabRail rail={tabs} counts={tabs.counts} />
        </div>
        <DirectoryList
          schools={answer.schools}
          readOnly={answer.readOnly}
          mayOpenProfile={answer.mayOpenProfile}
          mayOpenDistrict={open.includes('/districts/any')}
          mayOpenCluster={open.includes('/clusters/any')}
          mayTransfer={answer.mayTransferSchool}
          programForm={answer.programForm}
          clusters={answer.bulkClusters.map(({ value, label, disabled }) => ({ value, label, disabled }))}
          projects={answer.bulkProjects.map(({ value, label, block }) => ({ value, label: block ? `${label} (${block})` : label, disabled: Boolean(block) }))}
          listed={schoolsListed(directoryTotal(answer))}
          emptyMessage={emptyMessage(answer, query)}
          existingWebUrl={existingWebUrl}
          fy={filters.filters[0]?.value ?? ''}
        />
        {pager ? <Pager pager={pager} /> : null}
      </Card>
    </div>
  );
}
