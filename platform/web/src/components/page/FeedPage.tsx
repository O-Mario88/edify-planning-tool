/*
 * A page drawn from PageScreenService.GetPage, which Go answers for the
 * pages it has taken over: the header, then the blocks in the page's order,
 * then the bar for ticked rows. A reader the page refuses gets the not-found
 * page, one it sends on goes where the page says; a page (or a reader's version of it) Go does not answer yet, which a
 * gateway with no existing application behind it answers "unavailable",
 * says so and opens the existing web.
 */
import { notFound, redirect } from 'next/navigation';

import { loadDrawer } from '@/app/(app)/actions/drawer';
import type { PageAction } from '@/gen/edify/screens/v1/page_pb';
import { PageScreenService } from '@/gen/edify/screens/v1/page_screen_pb';
import type { GetPageResponse } from '@/gen/edify/screens/v1/page_screen_pb';
import { asReader } from '@/lib/auth';
import { environment } from '@/lib/environment';
import { actionHref, drawerPageHref, drawerParent, queryString, redirectOf, withDrawer } from '@/lib/feedPage';
import { gatewayClient, isNotFound, isUnavailable } from '@/lib/gateway';
import { firstAnswer, type SpellingAnswer } from '@/lib/pageSpellings';
import { profileTabs } from '@/lib/schoolProfile';
import { isPairedHome, mayBeRoleHome, roleHomeOf } from '@/lib/phoneHome';
import { reader } from '@/lib/reader';
import { requestView } from '@/lib/requestView';

import { PageHeader } from '../blocks/PageHeader';
import { TabRail } from '../blocks/TabRail';
import { PhoneHome } from '../phone/PhoneHome';
import { PhoneRoleHome } from '../phone/PhoneRoleHome';
import { PhonePage } from '../phone/PhonePage';
import { FeedBlocks } from './FeedBlocks';
import { NotMovedYet } from './NotMovedYet';
import { SelectionBar } from './SelectionBar';

/**
 * The gateway's answer for one spelling of a page, in the desktop's reading
 * or the phone's (the native app's).
 */
async function askSpelling(path: string, query: Record<string, string>, desktop: boolean): Promise<SpellingAnswer<GetPageResponse>> {
  return asReader(async (token) => {
    try {
      return { kind: 'page', page: await gatewayClient(PageScreenService, token).getPage({ path, query, desktop }) };
    } catch (error) {
      if (isNotFound(error)) return { kind: 'notFound' };
      if (isUnavailable(error)) return { kind: 'unavailable' };
      throw error;
    }
  });
}

/** A page's desktop reading, for a page drawn by its own components (the Calendar). */
export async function askPage(path: string, query: Record<string, string>): Promise<GetPageResponse | null> {
  const answer = await askSpelling(path, query, true);
  if (answer.kind === 'notFound') notFound();
  return answer.kind === 'page' ? answer.page : null;
}

/**
 * The first answer among the page's spellings: some pages are answered only
 * as "/x/" (the finance pages, every oversight page), others only as "/x".
 * A spelling the gateway does not know moves on to the next
 * (lib/pageSpellings); the page is not found only when none answers.
 */
export async function askFirst(
  paths: readonly string[],
  query: Record<string, string>,
  desktop: boolean,
): Promise<GetPageResponse | null> {
  const answer = await firstAnswer(paths, (path) => askSpelling(path, query, desktop));
  if (answer.kind === 'notFound') notFound();
  return answer.kind === 'page' ? answer.page : null;
}

export async function FeedPage({ path, query, alsoAs = [] }: { path: string; query: Record<string, string>; alsoAs?: readonly string[] }) {
  const existingWebUrl = environment().existingWebUrl;
  // The phone's reading on a phone, drawn in the native app's design (lib/viewport).
  const phone = (await requestView()) === 'phone';
  const answer = await askFirst([path, ...alsoAs], query, !phone);
  const existingHref = drawerPageHref(existingWebUrl, path, query);
  if (!answer) {
    // An address that is a drawer's opens over the page it belongs to.
    const drawerPath = `${path}${queryString(query)}`;
    if ((await loadDrawer(drawerPath)).drawer) redirect(withDrawer(drawerParent(path), drawerPath));
    return <NotMovedYet href={existingHref} />;
  }
  const elsewhere = redirectOf(answer.redirect, path, query);
  if (elsewhere) redirect(elsewhere);
  const pagePath = answer.webPath || path;
  const drawerHref = drawerPageHref(existingWebUrl, pagePath, query);
  const tabsRail = answer.tabs.length ? profileTabs(answer.tabs, pagePath, query.fy || '') : null;
  if (phone && isPairedHome(answer.blocks)) return <PhoneHome answer={answer} pagePath={pagePath} drawerHref={drawerHref} />;
  if (phone && mayBeRoleHome(pagePath)) {
    const { role, first } = await reader();
    const home = roleHomeOf(pagePath, role, answer.blocks);
    if (home) return <PhoneRoleHome answer={answer} home={home} first={first} pagePath={pagePath} drawerHref={drawerHref} />;
  }
  if (phone) return <PhonePage answer={answer} pagePath={pagePath} drawerHref={drawerHref} tabLinks={tabsRail?.tabs} />;
  const hrefOf = (action: PageAction) => actionHref(action, pagePath, drawerHref);
  return (
    // The existing page's own frame (its padding and width; a dashboard's
    // container, which its stylesheet's container queries read), else ours.
    <div className={answer.pageClass || 'mx-auto max-w-[1500px] space-y-3 px-4 pb-24 pt-4 sm:px-6 lg:pb-8'} data-page={pagePath}>
      {answer.header ? <PageHeader header={answer.header} hrefOf={hrefOf} /> : null}
      {tabsRail ? <TabRail rail={tabsRail} /> : null}
      <FeedBlocks blocks={answer.blocks} pagePath={pagePath} drawerHref={drawerHref} selectable={Boolean(answer.selection?.actions.length)} />
      {answer.selection?.actions.length ? <SelectionBar selection={answer.selection} pageHref={drawerHref} /> : null}
    </div>
  );
}
