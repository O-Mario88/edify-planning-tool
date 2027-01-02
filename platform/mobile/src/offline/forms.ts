/**
 * The records made in the field with no signal: a planned visit's completion,
 * a Project Coordinator's readiness, equipment, checks, lesson observations
 * and faults, and a regional role's country visit or meeting (who came and
 * its completion) and program quality observations. The phone
 * keeps a page's forms as the server draws them, and a form filled in
 * without a connection waits in a queue and is saved by the same call the
 * open form uses. Its form key goes with it every time, so a repeat after a
 * lost answer makes one record; a completion has none, and the server knows a
 * repeat by the visit and its Salesforce ID. Pure but for the store and the calls given
 * to it, so it is tested without a device.
 */
import { create, fromJsonString, toJsonString } from '@bufbuild/protobuf';

import { ApiError } from '../api/connect';
import { PageDrawerSchema } from '../gen/edify/screens/v1/drawer_pb';
import type { PageDrawer } from '../gen/edify/screens/v1/drawer_pb';
import type { GetPageResponse } from '../gen/edify/screens/v1/page_screen_pb';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import { fieldsOf } from '../ui/drawerLogic';
import { actionForError, retryDelayMs } from './queueLogic';
import type { FormFile, OfflineStore, QueuedForm, SavedForm } from './store';
import type { SyncResult } from './sync';

/** The hidden field that makes sending a form twice safe (edtech formKey). */
export const FORM_KEY = 'form_key';
/** Who records EdTech at a school. */
export const RECORDER = 'ProjectCoordinator';

const FORM_PATH = /\/edtech\/(?:schools\/[\w-]+\/(?:assess|equip|observe|fault)|equipment\/[\w-]+\/check)(?=["?#]|$)/g;

/** What a regional role records away from the office: a meeting's or a visit's outcome, and what was observed. */
const REGIONAL_PATH = /\/regional\/(?:meetings\/[0-9a-f-]{36}\/(?:complete|attendance\?state=present)|program\/quality\/observe\?[^"#]+)(?=["#]|$)/g;

const COMPLETION_PATH = /^\/my-plan\/[\w-]+\/complete-drawer$/;

/** The form that completes a planned visit. */
export const completionPath = (activityId: string) => `/my-plan/${activityId}/complete-drawer`;

/** Whether a form may wait on the phone for a connection. */
export function canWait(path: string): boolean {
  return new RegExp(`^(?:${FORM_PATH.source}|${REGIONAL_PATH.source})`).test(path) || COMPLETION_PATH.test(path);
}

/** The forms a school's EdTech page offers its reader. */
export function formPaths(page: GetPageResponse): string[] {
  return [...new Set(toJsonString(GetPageResponseSchema, page).match(FORM_PATH) ?? [])];
}

/** The forms a meeting's page, or a program record's, offers its reader. */
export function regionalFormPaths(page: GetPageResponse): string[] {
  return [...new Set(toJsonString(GetPageResponseSchema, page).match(REGIONAL_PATH) ?? [])];
}

/** Whether a page's own forms are kept once it was opened: one meeting's, or one program record's. */
export function isFieldPage(path: string): boolean {
  return /^\/regional\/(?:meetings\/[0-9a-f-]{36}|program\/records\/[\w-]+)$/.test(path);
}

export const schoolPage = (schoolId: string) => `/edtech/schools/${schoolId}`;

/** The school a page is about, or ''. */
export function schoolOfPage(path: string): string {
  return /^\/edtech\/schools\/([\w-]+)$/.exec(path)?.[1] ?? '';
}

export function keptForm(path: string, schoolId: string, drawer: PageDrawer, today: string): SavedForm {
  return { path, schoolId, title: drawer.title, about: drawer.subtitle, drawer: toJsonString(PageDrawerSchema, drawer), keptOn: today };
}

/** A kept form as it opens now: a new key, and today where it was dated (or ended) the day it was kept. */
export function openKept(form: SavedForm, key: string, today: string): PageDrawer {
  const drawer = create(PageDrawerSchema, fromJsonString(PageDrawerSchema, form.drawer, { ignoreUnknownFields: true }));
  for (const field of fieldsOf(drawer)) {
    if (field.name === FORM_KEY) field.value = key;
    else if (field.kind === 'date' && field.value === form.keptOn) field.value = today;
    if (field.maxDate === form.keptOn) field.maxDate = today;
  }
  return drawer;
}

/** Whether a failed save should wait on the phone rather than be shown as refused. */
export function isUnsent(cause: unknown): boolean {
  return cause instanceof ApiError && (cause.code === 'network' || cause.code === 'timeout');
}

/** The server calls the queue needs. */
export interface FormApi {
  saveDrawer(path: string, values: Readonly<Record<string, string>>): Promise<{ saved: boolean; message: string; error: string }>;
  /** Sends a file ahead of the save that uses it, and gives its id. */
  stageFile(file: Omit<FormFile, 'field'>, purpose?: string): Promise<string>;
}

/** The values with each file sent first and named by its id. */
export async function withFiles(api: FormApi, values: Readonly<Record<string, string>>, files: readonly FormFile[]): Promise<Record<string, string>> {
  const next = { ...values };
  for (const file of files) {
    if (!next[file.field]) continue;
    next[file.field] = await api.stageFile(file, file.purpose);
  }
  return next;
}

/** Sends the forms that wait, oldest first, one at a time. */
export async function sendForms(api: FormApi, store: OfflineStore, userId: string, now: () => number = Date.now): Promise<SyncResult> {
  const due = await store.dueForms(userId, now());
  const count = { sent: 0, waiting: 0, failed: 0 };
  for (const form of due) {
    await store.updateForm(form.id, { status: 'syncing' }, now());
    try {
      const answer = await api.saveDrawer(form.path, await withFiles(api, form.values, await store.filesOf(form.id)));
      if (answer.saved) {
        await store.updateForm(form.id, { status: 'synced', note: answer.message }, now());
        await store.dropFiles(form.id);
        count.sent += 1;
      } else {
        await store.updateForm(form.id, { status: 'failed', note: answer.error || 'This could not be saved.' }, now());
        count.failed += 1;
      }
    } catch (cause) {
      const code = cause instanceof ApiError ? cause.code : 'network';
      const action = actionForError(code);
      if (action === 'failed') {
        const note = cause instanceof Error && cause.message ? cause.message : 'This could not be saved.';
        await store.updateForm(form.id, { status: 'failed', note }, now());
        count.failed += 1;
        continue;
      }
      const needsSignIn = action === 'sign_in';
      await store.updateForm(
        form.id,
        {
          status: 'pending_sync',
          attempts: form.attempts + 1,
          nextTryAt: needsSignIn ? 0 : now() + retryDelayMs(form.attempts),
          note: needsSignIn ? 'Sign in again to send it.' : 'No connection to Edify. It will be sent when there is one.',
        },
        now(),
      );
      count.waiting += 1;
      if (needsSignIn || code === 'network' || code === 'timeout') {
        // The rest would fail the same way; they keep their place.
        return { ...count, waiting: due.length - count.sent - count.failed, needsSignIn };
      }
    }
  }
  return { ...count, needsSignIn: false };
}

/** A form just filled in, to wait on the phone. Correcting one that was refused keeps its place. */
export function queuedForm(input: { id: string; userId: string; path: string; drawer: PageDrawer; values: Readonly<Record<string, string>>; now: number; before?: QueuedForm }): QueuedForm {
  const { id, userId, path, drawer, values, now, before } = input;
  return {
    id, userId, path, title: drawer.title, about: drawer.subtitle, values: { ...values },
    drawer: toJsonString(PageDrawerSchema, drawer), status: 'saved_offline', attempts: 0, nextTryAt: 0,
    note: '', createdAt: before?.createdAt ?? now, updatedAt: now,
  };
}
