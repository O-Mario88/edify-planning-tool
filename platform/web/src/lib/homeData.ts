/**
 * Home's answer from Go (HomeScreenService): the page, its queue and its
 * To-Do figures, or where the reader starts instead, or "not moved yet".
 * Shared by the Home page and the redesigned Today (177 stage D), so both
 * read Go the same way and with the reader's own token.
 */
import { notFound } from 'next/navigation';

import { IdentityService } from '@/gen/edify/identity/v1/identity_pb';
import { HomeScreenService } from '@/gen/edify/screens/v1/home_pb';
import type { GetHomeQueueResponse, GetHomeResponse, HomeFigure, HomeShortcut } from '@/gen/edify/screens/v1/home_pb';
import { asReader } from '@/lib/auth';
import { gatewayClient, isNotFound, isUnavailable } from '@/lib/gateway';
import { withRouteShortcut } from '@/lib/routePlanner';

export type HomeParts = {
  home: GetHomeResponse;
  /** Quick access on a phone: the gateway's own, My Plan in its place (owner, 2026-12-26). */
  phoneShortcuts: HomeShortcut[];
  queue: GetHomeQueueResponse;
  figures: HomeFigure[];
  total: number | undefined;
  /** The reader's active role, as the session holds it. */
  role: string;
};
export type HomeAnswer = { kind: 'home'; parts: HomeParts } | { kind: 'elsewhere'; url: string } | { kind: 'notMoved' } | { kind: 'appOnly' };

/** Roles whose work lives only in the Edify app: Home is not theirs on the web. */
const APP_ONLY_ROLES: ReadonlySet<string> = new Set(['ClusterLeader']);

/** Each part of Home; where the reader starts instead; or not moved yet. */
export async function askHome(): Promise<HomeAnswer> {
  return asReader(async (token): Promise<HomeAnswer> => {
    const client = gatewayClient(HomeScreenService, token);
    try {
      const [answer, session] = await Promise.all([client.getHome({}), gatewayClient(IdentityService, token).getSession({})]);
      // From a laptop up, Quick access opens Smart Route in My Plan's place for a role that plans routes.
      const role = session.session?.activeRole ?? '';
      const home = { ...answer, shortcuts: withRouteShortcut(answer.shortcuts, role) };
      if (home.redirectUrl) return { kind: 'elsewhere', url: home.redirectUrl };
      const phoneShortcuts = answer.shortcuts;
      const queue = await client.getHomeQueue({});
      if (queue.todoFiguresLater) {
        const later = await client.getHomeTodoFigures({});
        return { kind: 'home', parts: { home, phoneShortcuts, queue, figures: later.queueFigures, total: later.priorityTotal, role } };
      }
      return { kind: 'home', parts: { home, phoneShortcuts, queue, figures: queue.queueFigures, total: queue.priorityTotal, role } };
    } catch (error) {
      if (isNotFound(error)) {
        const session = await gatewayClient(IdentityService, token).getSession({});
        if (APP_ONLY_ROLES.has(session.session?.activeRole ?? '')) return { kind: 'appOnly' };
        notFound();
      }
      if (isUnavailable(error)) return { kind: 'notMoved' };
      throw error;
    }
  });
}
