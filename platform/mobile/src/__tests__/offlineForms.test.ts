import { create } from '@bufbuild/protobuf';

import { ApiError, multipart } from '../api/connect';
import { PageDrawerSchema } from '../gen/edify/screens/v1/drawer_pb';
import type { PageDrawer } from '../gen/edify/screens/v1/drawer_pb';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import { isEdTechPage } from '../nativePages';
import { canWait, completionPath, formPaths, isFieldPage, isUnsent, keptForm, openKept, queuedForm, regionalFormPaths, schoolOfPage, sendForms } from '../offline/forms';
import type { FormApi } from '../offline/forms';
import { memoryStore } from '../offline/memoryStore';
import type { FormFile, OfflineStore } from '../offline/store';
import { fieldsOf, initialValues } from '../ui/drawerLogic';

const PATH = '/edtech/schools/abc123/assess';
const field = (name: string, kind: string, value = '') => ({ kind: { case: 'field' as const, value: { name, kind, value } } });
const drawer = (): PageDrawer =>
  create(PageDrawerSchema, {
    title: 'Assess readiness',
    subtitle: 'Kasana Primary',
    submitLabel: 'Save',
    canSubmit: true,
    items: [field('form_key', 'hidden', 'first'), field('on', 'date', '2026-12-20'), field('note', 'textarea'), field('photo', 'file')],
  });

const photo: FormFile = { field: 'photo', name: 'room.jpg', mimeType: 'image/jpeg', bytes: new Uint8Array([1, 2, 3]), purpose: 'document' };

type Answer = () => Promise<{ saved: boolean; message: string; error: string }>;
const saved: Answer = async () => ({ saved: true, message: 'Saved.', error: '' });
const fails = (code: string): Answer => async () => {
  throw new ApiError('refused', code, '', '');
};

function server(answers: Answer[]): FormApi & { sent: { path: string; values: Record<string, string> }[]; files: string[] } {
  const sent: { path: string; values: Record<string, string> }[] = [];
  const files: string[] = [];
  return {
    sent,
    files,
    async saveDrawer(path, values) {
      sent.push({ path, values: { ...values } });
      const next = answers.shift();
      if (!next) throw new Error('unexpected send');
      return next();
    },
    async stageFile(file, purpose) {
      files.push(`${file.name} ${purpose}`);
      return `staged-${files.length}`;
    },
  };
}

const waiting = (id: string, now: number, values: Record<string, string> = {}) =>
  queuedForm({ id, userId: 'u1', path: PATH, drawer: drawer(), values: { form_key: id, ...values }, now });

describe('which forms wait on the phone', () => {
  it('takes what is recorded at a school, and nothing that decides', () => {
    for (const path of [PATH, '/edtech/schools/a_b-c/fault', '/edtech/equipment/x1/check', `${PATH}?from=visit`, completionPath('act1')]) expect(canWait(path)).toBe(true);
    for (const path of ['/edtech/readiness/x/confirm', '/edtech/plans/x/approve', '/fund-requests/weekly/new', '/edtech/schools/a/assess/more', '/my-plan/act1/cancel-drawer', '/my-plan/act1/complete-drawer/x']) {
      expect(canWait(path)).toBe(false);
    }
  });

  const MEETING = '/regional/meetings/141a1049-7863-4bd0-93d3-2022cf325ca6';
  const OBSERVE = '/regional/program/quality/observe?about=school%3Aabc&category=visit&fy=2027';

  it('takes a country visit’s outcome and an observation, and nothing else of a regional role', () => {
    for (const path of [`${MEETING}/complete`, `${MEETING}/attendance?state=present`, OBSERVE]) expect(canWait(path)).toBe(true);
    for (const path of [MEETING, `${MEETING}/cancel`, `${MEETING}/complete/x`, `${MEETING}/attendance?state=absent`, '/regional/meetings/plan', '/regional/program/quality/observe', '/regional/program/reports/new', '/regional/budget/requests/r1/approve']) {
      expect(canWait(path)).toBe(false);
    }
  });

  it('finds the forms of a visit and of a program record, and knows their pages', () => {
    const page = create(GetPageResponseSchema, {
      header: {
        title: 'Visit to Rwanda',
        actions: [`${MEETING}/complete`, `${MEETING}/attendance?state=present`, `${MEETING}/move`, OBSERVE].map((href, i) => ({ key: `${i}`, label: href, href, drawer: true })),
      },
    });
    expect(regionalFormPaths(page)).toEqual([`${MEETING}/complete`, `${MEETING}/attendance?state=present`, OBSERVE]);
    for (const path of [MEETING, '/regional/program/records/school-abc']) expect(isFieldPage(path)).toBe(true);
    for (const path of ['/regional/meetings', `${MEETING}/complete`, '/regional/program/quality']) expect(isFieldPage(path)).toBe(false);
  });

  it('finds a school page’s own forms once each', () => {
    const page = create(GetPageResponseSchema, {
      header: {
        title: 'Kasana',
        actions: [
          { key: 'a', label: 'Assess readiness', href: PATH, drawer: true },
          { key: 'b', label: 'Again', href: PATH, drawer: true },
          { key: 'c', label: 'Check', href: '/edtech/equipment/k9/check', drawer: true },
          { key: 'd', label: 'Confirm', href: '/edtech/readiness/r1/confirm', drawer: true },
        ],
      },
    });
    expect(formPaths(page)).toEqual([PATH, '/edtech/equipment/k9/check']);
  });

  it('knows a school’s EdTech page, and that files open on the web', () => {
    expect(schoolOfPage('/edtech/schools/abc123')).toBe('abc123');
    expect(schoolOfPage(PATH)).toBe('');
    expect(isEdTechPage('/edtech/workspace')).toBe(true);
    expect(isEdTechPage('/edtech/files/plan/1')).toBe(false);
    expect(isEdTechPage('/edtech/oversight/export')).toBe(false);
  });
});

describe('a kept form', () => {
  it('opens with a new key and today’s date, however old it is', () => {
    const values = initialValues(openKept(keptForm(PATH, 'abc123', drawer(), '2026-12-20'), 'second', '2026-12-25'));
    expect(values).toMatchObject({ form_key: 'second', on: '2026-12-25' });
  });

  it('keeps a date that is not the day it was kept', () => {
    expect(initialValues(openKept(keptForm(PATH, 'abc123', drawer(), '2026-12-22'), 'k', '2026-12-25')).on).toBe('2026-12-20');
  });

  it('lets a visit’s completion be dated the day it is made, not only the day the form was kept', () => {
    const kept = keptForm(
      completionPath('act1'),
      'abc123',
      create(PageDrawerSchema, {
        title: 'Complete school visit at Kasana',
        canSubmit: true,
        items: [{ kind: { case: 'field', value: { name: 'actual_delivery_date', label: 'Date', kind: 'date', value: '2026-12-26', maxDate: '2026-12-23' } } }],
      }),
      '2026-12-23',
    );
    const [field] = fieldsOf(openKept(kept, 'k', '2026-12-26'));
    expect([field?.value, field?.maxDate]).toEqual(['2026-12-26', '2026-12-26']);
  });
});

describe('sending the forms that wait', () => {
  let store: OfflineStore;
  beforeEach(() => {
    store = memoryStore();
  });

  it('sends the oldest first, its file before it, then forgets the file', async () => {
    await store.addForm(waiting('b', 2), []);
    await store.addForm(waiting('a', 1, { photo: 'room.jpg' }), [photo]);
    const api = server([saved, saved]);
    expect(await sendForms(api, store, 'u1', () => 10)).toEqual({ sent: 2, waiting: 0, failed: 0, needsSignIn: false });
    expect(api.sent.map((s) => s.values.form_key)).toEqual(['a', 'b']);
    expect(api.sent[0]?.values.photo).toBe('staged-1');
    expect(api.files).toEqual(['room.jpg document']);
    expect(await store.filesOf('a')).toEqual([]);
    expect((await store.forms('u1')).map((f) => f.status)).toEqual(['synced', 'synced']);
  });

  it('keeps every form when the signal goes, and sends the same key again', async () => {
    await store.addForm(waiting('a', 1), []);
    await store.addForm(waiting('b', 2), []);
    const api = server([fails('network'), saved, saved]);
    expect((await sendForms(api, store, 'u1', () => 1000)).waiting).toBe(2);
    expect(await store.dueForms('u1', 2000)).toHaveLength(1);
    expect((await sendForms(api, store, 'u1', () => 60_000)).sent).toBe(2);
    expect(api.sent.map((s) => s.values.form_key)).toEqual(['a', 'a', 'b']);
  });

  it('keeps the file when the save after it is lost', async () => {
    await store.addForm(waiting('a', 1, { photo: 'room.jpg' }), [photo]);
    await sendForms(server([fails('timeout')]), store, 'u1', () => 1);
    expect(await store.filesOf('a')).toHaveLength(1);
  });

  it('stops on a refusal with the reason, and a correction goes in its place', async () => {
    const before = waiting('a', 1);
    await store.addForm(before, []);
    const refused: Answer = async () => ({ saved: false, message: '', error: 'This school already has an assessment from that day.' });
    expect((await sendForms(server([refused]), store, 'u1', () => 5)).failed).toBe(1);
    const [stopped] = await store.forms('u1');
    expect(stopped).toMatchObject({ status: 'failed', note: 'This school already has an assessment from that day.' });
    expect(await store.dueForms('u1', 1e12)).toHaveLength(0);
    await store.addForm(queuedForm({ id: 'a', userId: 'u1', path: PATH, drawer: drawer(), values: { form_key: 'a', on: '2026-12-24' }, now: 9, before }), []);
    const api = server([saved]);
    await sendForms(api, store, 'u1', () => 10);
    expect(api.sent[0]?.values.on).toBe('2026-12-24');
    expect(await store.forms('u1')).toHaveLength(1);
  });

  it('keeps everything for an expired sign-in, and another person’s forms are never sent', async () => {
    await store.addForm(waiting('a', 1), []);
    await store.addForm({ ...waiting('x', 1), userId: 'u2' }, []);
    const api = server([fails('unauthenticated')]);
    expect(await sendForms(api, store, 'u1', () => 5)).toEqual({ sent: 0, waiting: 1, failed: 0, needsSignIn: true });
    expect(api.sent).toHaveLength(1);
    await store.keepForms('u2', 's', [keptForm(PATH, 's', drawer(), '2026-12-20')]);
    await store.forgetOthers('u1');
    expect(await store.keptForm('u2', PATH)).toBeNull();
    expect(await store.forms('u2')).toHaveLength(1);
  });

  it('sends again what a crash left half sent', async () => {
    await store.addForm({ ...waiting('a', 1), status: 'syncing' }, []);
    await store.recoverSyncing();
    expect(await store.dueForms('u1', 5)).toHaveLength(1);
  });

  it('takes only a lost connection for one', () => {
    expect(isUnsent(new ApiError('', 'network', '', ''))).toBe(true);
    expect(isUnsent(new ApiError('', 'permission_denied', '', ''))).toBe(false);
  });
});

describe('a file sent from the phone', () => {
  it('is one multipart part, its name unable to break out of the header', () => {
    const body = String.fromCharCode(...multipart({ name: 'a"\r\nX: é.pdf', mimeType: 'application/pdf\r\nX: 1', bytes: new Uint8Array([65, 66]) }, 'edge'));
    expect(body).toBe('--edge\r\nContent-Disposition: form-data; name="file"; filename="a___X: _.pdf"\r\nContent-Type: application/octet-stream\r\n\r\nAB\r\n--edge--\r\n');
  });
});

describe('a country visit recorded with no signal', () => {
  it('goes in the order it was made, to its own visit, once', async () => {
    const at = '/regional/meetings/141a1049-7863-4bd0-93d3-2022cf325ca6';
    const store = memoryStore();
    const form = (id: string, path: string, values: Record<string, string>, now: number) => queuedForm({ id, userId: 'u1', path, drawer: drawer(), values, now });
    await store.addForm(form('f1', `${at}/attendance?state=present`, { state: 'present' }, 1), []);
    await store.addForm(form('f2', `${at}/complete`, { day: '2026-12-28', topics: 'The term' }, 2), []);
    const lost = server([saved, fails('network')]);
    expect(await sendForms(lost, store, 'u1', () => 10)).toMatchObject({ sent: 1, waiting: 1 });
    const back = server([saved]);
    expect(await sendForms(back, store, 'u1', () => 10_000_000)).toMatchObject({ sent: 1, waiting: 0 });
    expect([...lost.sent, ...back.sent].map((s) => s.path)).toEqual([`${at}/attendance?state=present`, `${at}/complete`, `${at}/complete`]);
    expect(back.sent[0]?.values).toEqual({ day: '2026-12-28', topics: 'The term' });
    expect(await store.dueForms('u1', 20_000_000)).toEqual([]);
  });
});
