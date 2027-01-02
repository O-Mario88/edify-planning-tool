import { RefreshInbox } from '@/components/blocks/RefreshInbox';
import { NotificationButton } from '@/components/notifications/NotificationButton';
import { NotificationStatusAction } from '@/gen/edify/screens/v1/notification_center_pb';
import { BUTTON_OUTLINE } from '@/components/blocks/buttons';
import type { Metadata } from 'next';
import Link from 'next/link';
import { notFound } from 'next/navigation';
import { Code, ConnectError } from '@connectrpc/connect';

import { NotificationCenterService } from '@/gen/edify/screens/v1/notification_center_pb';
import type { GetNotificationCenterResponse } from '@/gen/edify/screens/v1/notification_center_pb';
import { Card } from '@/components/blocks/Card';
import { FilterBar } from '@/components/blocks/FilterBar';
import { KpiStrip } from '@/components/blocks/KpiStrip';
import { PageHeader } from '@/components/blocks/PageHeader';
import { Pager } from '@/components/blocks/Pager';
import { PushToggle } from '@/components/notifications/PushToggle';
import { NotMovedYet } from '@/components/page/NotMovedYet';
import { NotificationList } from '@/components/notifications/NotificationList';
import { asReader } from '@/lib/auth';
import { environment } from '@/lib/environment';
import { gatewayClient, isNotFound } from '@/lib/gateway';
import {
  NOTIFICATIONS_PATH,
  PRIORITY_CHOICES,
  STATUS_CHOICES,
  categoryChoices,
  keptQuery,
  notificationHeader,
  notificationPager,
  notificationQuery,
  notificationRequest,
  notificationStrip,
} from '@/lib/notificationCenter';
import { hrefWith } from '@/lib/pager';

export const metadata: Metadata = { title: 'Notifications — Edify' };

type Search = Promise<Record<string, string | string[] | undefined>>;

/** The gateway does not serve the page here yet (docs/migration/43). */
function isUnavailable(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unavailable;
}

/*
 * The notification centre, drawn from the gateway's answer, which Go reads
 * (NotificationCenterService; docs/migration/43-notifications.md).
 */
export default async function NotificationsPage({ searchParams }: { searchParams: Search }) {
  const search = await searchParams;
  const query = notificationQuery(search);
  // A tap on a notification that could not go on to its record.
  const told = search.gone === '1' ? 'What that notification was about is no longer there. It is kept here as history.'
    : search.role === '1' ? 'That notification is for another of your roles. Switch role to open it.' : '';
  const existingWebUrl = environment().existingWebUrl;
  const answer = await asReader(async (token): Promise<GetNotificationCenterResponse | null> => {
    try {
      return await gatewayClient(NotificationCenterService, token).getNotificationCenter(notificationRequest(query));
    } catch (error) {
      if (isNotFound(error)) notFound();
      if (isUnavailable(error)) return null;
      throw error;
    }
  });
  if (answer === null) return <NotMovedYet href={`${existingWebUrl}${NOTIFICATIONS_PATH}`} />;

  const filters = answer.filters;
  const pager = notificationPager(answer, query);
  const kept = keptQuery(query);
  const actionRequiredHref = hrefWith(NOTIFICATIONS_PATH, kept, { action_required: filters?.actionRequired ? '' : 'true', page: '' });
  const hidden: Record<string, string> = {};
  if (filters?.q) hidden.q = filters.q;
  if (filters?.actionRequired) hidden.action_required = 'true';

  return (
    <div className="mx-auto max-w-[1500px] space-y-4 px-4 pb-5 pt-5 sm:px-6">
      <RefreshInbox />
      <PageHeader header={notificationHeader()} hrefOf={() => NOTIFICATIONS_PATH}>
        <NotificationButton action={NotificationStatusAction.READ_ALL} className={BUTTON_OUTLINE}>Mark All Read</NotificationButton>
        <NotificationButton action={NotificationStatusAction.ARCHIVE_READ} className={BUTTON_OUTLINE}>Archive All Read</NotificationButton>
      </PageHeader>
      {told ? <p role="status" className="card p-4 text-[13px] font-semibold">{told}</p> : null}
      <section id="delivery-settings" aria-label="Notifications on this device" className="card space-y-2 p-4">
        <PushToggle />
        <Link href="/settings/notifications" className="inline-block text-[13px] font-bold text-[var(--brand-primary-text)] hover:underline">
          Choose what you are told about, quiet hours and email →
        </Link>
      </section>
      <KpiStrip strip={notificationStrip(answer)} />
      <FilterBar
        action={NOTIFICATIONS_PATH}
        label="Notification filters"
        clearHref={NOTIFICATIONS_PATH}
        hidden={hidden}
        filters={[
          { name: 'status', label: 'Status', value: filters?.status ?? 'all', options: STATUS_CHOICES },
          { name: 'priority', label: 'Priority', value: filters?.priority ?? '', options: PRIORITY_CHOICES },
          { name: 'category', label: 'Category', value: filters?.category ?? '', options: categoryChoices(answer) },
        ]}
      />
      <div className="flex items-center justify-between gap-4">
        <a href={actionRequiredHref} role="checkbox" aria-checked={filters?.actionRequired ?? false} className="flex items-center gap-2 text-[13px] font-bold text-[var(--edify-text-muted)]">
          <span aria-hidden="true" className={`grid h-4 w-4 place-items-center rounded-[4px] border border-[var(--edify-border-strong)] ${filters?.actionRequired ? 'bg-[var(--brand-primary)] text-white' : ''}`}>
            {filters?.actionRequired ? '✓' : ''}
          </span>
          Action Required Only
        </a>
        <a href={NOTIFICATIONS_PATH} className="flex h-8 items-center rounded-[var(--radius-control)] border border-[var(--edify-border)] px-4 text-[12px] font-bold">
          Reset Filters
        </a>
      </div>
      <Card flush label="Notifications">
        <NotificationList items={answer.notifications} existingWebUrl={existingWebUrl} />
        {pager ? <Pager pager={pager} /> : null}
      </Card>
    </div>
  );
}
