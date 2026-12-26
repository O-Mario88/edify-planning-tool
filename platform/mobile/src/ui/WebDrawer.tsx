/**
 * One of the web's drawers, drawn natively: read from the drawer the web
 * renders for the same person and saved by the web view that saves it
 * (apps.mobile_feed SchoolDrawerFeedView). Its parts are the drawer's own —
 * notes, headings, figures and fields, in order — and what its script does
 * (a field shown for one choice, a list another field reloads, a list tied
 * to another field's choice) follows drawerLogic. A refused save comes back
 * as the drawer again, the web's errors in it.
 */
import { fromJsonString } from '@bufbuild/protobuf';
import * as Crypto from 'expo-crypto';
import { useCallback, useEffect, useRef, useState } from 'react';
import { ActivityIndicator } from 'react-native';

import { ApiError } from '../api/connect';
import { describe, useSession } from '../auth/SessionContext';
import { PageDrawerSchema } from '../gen/edify/screens/v1/drawer_pb';
import type { PageDrawer } from '../gen/edify/screens/v1/drawer_pb';
import type { DrawerField } from '../gen/edify/screens/v1/form_pb';
import { canWait, isUnsent, openKept, withFiles } from '../offline/forms';
import { todayLocal, useOffline } from '../offline/OfflineContext';
import type { FormFile, QueuedForm } from '../offline/store';
import { useTheme } from '../theme';
import { Drawer } from './Drawer';
import { DiscardPrompt, DrawerButton, DrawerNote } from './drawerParts';
import { DrawerItemView } from './drawerFields';
import { FileContext, withFile } from './fileField';
import { ExportProgress } from './ExportProgress';
import { usePageLink } from './page/shared';
import { clearedBy, initialValues, isShown, missingField, redrawPath, redrawnValues, valuesToSend, withHiddenReset } from './drawerLogic';
import type { Reloaded } from './drawerLogic';
import { savedWords } from './page/savedWords';

/** Which drawer: one of a school's (edit, close, ssa-entry), or any drawer a
 * page opens, by its web path, or a form filled in on this phone that was
 * refused and is being corrected. */
export type DrawerSource = { readonly schoolId: string; readonly kind: string } | { readonly path: string } | { readonly form: QueuedForm };

interface WebDrawerProps {
  readonly source: DrawerSource;
  readonly onClose: () => void;
  /** Saved: the web's confirmation, and where the web went next (or ''). */
  readonly onSaved: (message: string, redirect: string) => void;
  /** The feed does not draw this drawer: its opener takes it elsewhere. */
  readonly onUnavailable?: () => void;
}

export function WebDrawer({ source, onClose, onSaved, onUnavailable }: WebDrawerProps) {
  const { api } = useSession();
  const openLink = usePageLink();
  const { colors } = useTheme();
  const { store, account, saveForm } = useOffline();
  const [files, setFiles] = useState<readonly FormFile[]>([]);
  const hold = useCallback((file: FormFile) => setFiles((now) => withFile(now, file)), []);
  /** Opened from the phone's copy: it is saved on the phone first. */
  const [isKept, setIsKept] = useState('form' in source);
  const [drawer, setDrawer] = useState<PageDrawer | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [reloaded, setReloaded] = useState<Reloaded>({});
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [isAsking, setIsAsking] = useState(false);
  /** The last redraw asked for: an earlier one's answer is dropped. */
  const redraw = useRef(0);
  const [refusals, setRefusals] = useState(0);
  /** An export drawer's file being prepared (the drawer stays open on it, as on the web). */
  const [exportJob, setExportJob] = useState('');

  /** As the web's drawer: closing with typed changes asks first. */
  function requestClose() {
    if (isDirty) {
      setIsAsking(true);
      return;
    }
    onClose();
  }

  const sourceKey = 'form' in source ? source.form.id : 'path' in source ? source.path : `${source.schoolId}/${source.kind}`;
  useEffect(() => {
    if ('form' in source) {
      const { form } = source;
      setDrawer(fromJsonString(PageDrawerSchema, form.drawer, { ignoreUnknownFields: true }));
      setValues({ ...form.values });
      setError(form.note);
      void store?.filesOf(form.id).then(setFiles);
      return;
    }
    const loading =
      'path' in source
        ? api.getDrawer(source.path).then((answer) => {
            if (!answer.drawer) {
              throw new Error(answer.refusal || 'This drawer could not be loaded. Please try again.');
            }
            return answer.drawer;
          })
        : api.getSchoolDrawer(source.schoolId, source.kind);
    loading
      .then((answer) => {
        setDrawer(answer);
        setValues(initialValues(answer));
      })
      .catch(async (cause: unknown) => {
        // No signal: the phone's own copy of the form, where it keeps one.
        const kept = 'path' in source && isUnsent(cause) && canWait(source.path) && account ? await store?.keptForm(account.userId, source.path) : null;
        if (kept) {
          const again = openKept(kept, Crypto.randomUUID(), todayLocal());
          setIsKept(true);
          setDrawer(again);
          setValues(initialValues(again));
          return;
        }
        if (onUnavailable && cause instanceof ApiError && cause.code === 'not_found') {
          onUnavailable();
          return;
        }
        setError(describe(cause));
      });
    // The source is named by its key; a new object for the same drawer does not reload it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, sourceKey]);

  function change(field: DrawerField, value: string) {
    if (!drawer) {
      return;
    }
    setIsDirty(true);
    const cleared = clearedBy(drawer, field.name);
    setValues((current) =>
      withHiddenReset(drawer, {
        ...current,
        [field.name]: value,
        ...Object.fromEntries(cleared.map((name) => [name, ''])),
      }),
    );
    const again = redrawPath(drawer, field, { ...values, [field.name]: value });
    if (again) {
      redraw.current += 1;
      const turn = redraw.current;
      api
        .getDrawer(again)
        .then((answer) => {
          const next = answer.drawer;
          if (turn !== redraw.current) {
            return;
          }
          if (!next) {
            setError(answer.refusal || 'This drawer could not be loaded. Please try again.');
            return;
          }
          setError('');
          setDrawer(next);
          setReloaded({});
          setValues((current) => redrawnValues(drawer, next, current));
        })
        .catch((cause: unknown) => setError(describe(cause)));
      return;
    }
    if (field.reloadsPath && field.reloadsTarget) {
      const target = field.reloadsTarget;
      api
        .getDrawerOptions({ source: field.reloadsPath, name: field.name, value })
        .then((options) => setReloaded((current) => ({ ...current, [target]: options })))
        .catch((cause: unknown) => setError(describe(cause)));
    }
  }

  async function save() {
    if (!drawer) {
      return;
    }
    // As the browser does, a required field left empty stops the save here.
    const missing = missingField(drawer, values);
    if (missing) {
      setError(`${missing} is required.`);
      setRefusals((count) => count + 1);
      return;
    }
    setIsBusy(true);
    setError('');
    const sent = valuesToSend(drawer, values);
    const path = 'form' in source ? source.form.path : 'path' in source ? source.path : '';
    const keep = async () => {
      const waiting = await saveForm({ path, drawer, values: sent, files, before: 'form' in source ? source.form : undefined });
      if (waiting.status === 'failed') {
        setError(waiting.note);
        setRefusals((count) => count + 1);
        return;
      }
      onSaved(waiting.status === 'synced' ? savedWords(waiting.note) : 'Saved on this phone. It is sent when there is a connection.', '');
    };
    try {
      if (isKept || 'form' in source) {
        await keep();
        return;
      }
      const answer =
        'path' in source ? await api.saveDrawer(source.path, await withFiles(api, sent, files)) : await api.saveSchoolDrawer(source.schoolId, source.kind, sent);
      const job = 'exportJob' in answer ? answer.exportJob : '';
      if (answer.saved && job) {
        setIsDirty(false);
        setExportJob(job);
        return;
      }
      if (answer.saved) {
        onSaved(savedWords(answer.message), answer.redirect);
        return;
      }
      if (answer.drawer) {
        setDrawer(answer.drawer);
        setValues({ ...initialValues(answer.drawer), ...values });
      }
      setError(answer.error);
      setRefusals((count) => count + 1);
    } catch (cause) {
      if (!isKept && isUnsent(cause) && canWait(path) && account) {
        // The signal went: the same form, with its key, waits on the phone.
        await keep().catch((failure: unknown) => setError(describe(failure)));
        return;
      }
      setError(describe(cause));
      setRefusals((count) => count + 1);
    } finally {
      setIsBusy(false);
    }
  }

  const otherAction = drawer?.otherAction;
  const footer = exportJob ? (
    <DrawerButton label="Close" onPress={onClose} />
  ) : drawer ? (
    <>
      <DrawerButton label={drawer.cancelLabel || 'Cancel'} onPress={requestClose} />
      {otherAction ? <DrawerButton label={otherAction.text} onPress={() => openLink(otherAction.href, otherAction.drawer)} /> : null}
      {drawer.canSubmit ? (
        <DrawerButton label={drawer.submitLabel} onPress={() => void save()} isPrimary isBusy={isBusy} />
      ) : null}
    </>
  ) : undefined;

  return (
    <Drawer
      title={drawer?.title ?? ''}
      subtitle={drawer?.subtitle}
      onClose={requestClose}
      hasRequired={!exportJob && drawer?.hasRequired}
      footer={footer}
      topKey={refusals}
      overlay={isAsking ? <DiscardPrompt onKeep={() => setIsAsking(false)} onDiscard={onClose} /> : undefined}
    >
      {error ? <DrawerNote tone="danger" text={error} /> : null}
      {exportJob ? (
        <ExportProgress jobId={exportJob} />
      ) : drawer ? (
        <FileContext.Provider value={hold}>
          {isKept ? <DrawerNote tone="info" text="This form is saved on this phone first and sent when there is a connection." /> : null}
          {drawer.items.map((item, index) =>
            isShown(item.showWhen, values) ? (
              <DrawerItemView key={`${item.kind.case}-${index}`} item={item} values={values} reloaded={reloaded} onChange={change} />
            ) : null,
          )}
        </FileContext.Provider>
      ) : error ? null : (
        <ActivityIndicator color={colors.primary} accessibilityLabel="Loading" />
      )}
    </Drawer>
  );
}
