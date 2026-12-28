/**
 * Any page the app draws from its components (My Plan, To-Do, Dashboard,
 * Clusters, Budget …): the page the web renders for the same person, drawn
 * natively — its back link, eyebrow, title, description, pills and buttons,
 * its tabs, and its blocks.
 *
 * A link that only changes this page's own query (its tabs, filters,
 * pagers) stays on the screen. A page the app draws opens natively, a
 * school opens its profile, and everything else opens on the web — a
 * drawer on the page its record belongs to.
 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { ComponentRef } from 'react';
import { Linking, Pressable, RefreshControl, ScrollView, StyleSheet, Text, View } from 'react-native';
import type { NativeScrollEvent, NativeSyntheticEvent } from 'react-native';
import { ChevronLeft, Download } from 'lucide-react-native';

import { ApiError, isUnreached } from '../api/connect';
import { describe, useSession } from '../auth/SessionContext';
import { GetPageResponseSchema } from '../gen/edify/screens/v1/page_screen_pb';
import type { GetPageResponse } from '../gen/edify/screens/v1/page_screen_pb';
import type { PageAction } from '../gen/edify/screens/v1/page_pb';
import { fonts, radius, useTheme } from '../theme';
import { MakeRoomContext } from '../ui/Dropdown';
import { PageBlocksView } from '../ui/page/PageBlocksView';
import { PageSkeleton } from '../ui/page/PageSkeleton';
import { ActionButton, Badge, Description, TabRail } from '../ui/page/PageHeaderParts';
import {
  asksForFile,
  isDrawerOnly,
  keepAnchor,
  onwardFrom,
  overItsPage,
  planningDrawerOf,
  schoolOf,
  selectionPath,
  webPageFor,
} from '../ui/page/pageLinks';
import type { PlanningDrawerLink } from '../ui/page/pageLinks';
import { PageFormContext, PageLinkContext, PickContext } from '../ui/page/shared';
import { SelectionBar } from '../ui/page/SelectionBar';
import { Drawer } from '../ui/Drawer';
import { KeptNote } from '../offline/KeptNote';
import { pageName } from '../offline/keptAnswers';
import { KeptForms } from '../offline/KeptForms';
import { useOffline } from '../offline/OfflineContext';
import { SavedSchools } from '../offline/OfflineScreens';
import { isFieldPage, schoolOfPage } from '../offline/forms';
import { isNotDrawn } from '../webOnly';
import { WebOnlyScreen } from './MoreScreen';
import { WebDrawer } from '../ui/WebDrawer';
import { PlanningDrawer } from '../ui/planning/PlanningDrawer';
import { FormScroll } from '../ui/FormScroll';

type Query = Readonly<Record<string, string>>;

const TOAST_MS = 4000;
/** A link that opens one of the page's own dialogs ("#dialog=showMscs"). */
const DIALOG_HREF = '#dialog=';
const MY_PLAN = '/my-plan';

interface PageScreenProps {
  /** The page's web path ("/my-plan"). */
  readonly path: string;
  /** What the link that opened it was called, for a page the app does not draw. */
  readonly label?: string;
  /** The query the page opened with ("?fy=2026"). */
  readonly initialQuery?: Query;
  /** The drawer the page opened with on top, by its path (a link to one record). */
  readonly initialDrawer?: string;
  /** The part of the page it opened at ("completion-reviews"). */
  readonly initialAnchor?: string;
  /** Whether the app draws a web path itself. */
  readonly isNative: (path: string) => boolean;
  /** Open a path the app draws (another page, a tab). */
  readonly onOpen: (url: string) => void;
  /** Open a path in this page's place: this address only led there, so going back does not return to it. */
  readonly onReplace: (url: string) => void;
  /** Open a school's profile. */
  readonly onOpenSchool: (schoolId: string) => void;
}

export function PageScreen({
  path,
  label = '',
  initialQuery = {},
  initialDrawer = '',
  initialAnchor = '',
  isNative,
  onOpen,
  onReplace,
  onOpenSchool,
}: PageScreenProps) {
  const { api, environment, signOut } = useSession();
  const { colors } = useTheme();
  const { keepPageForms, keepSchoolForms, askKept, account } = useOffline();
  /** The school whose EdTech page this is, or ''. */
  const school = schoolOfPage(path);
  const [query, setQuery] = useState<Query>(initialQuery);
  const [data, setData] = useState<GetPageResponse | null>(null);
  const [error, setError] = useState('');
  /** When what is shown was read, while it is the phone's own copy; 0 for the server's answer. */
  const [keptAt, setKeptAt] = useState(0);
  /** Counts what was asked, so that a slow answer never replaces a later one. */
  const asked = useRef(0);
  const [isBusy, setIsBusy] = useState(false);
  const [isWebOnly, setIsWebOnly] = useState(false);
  /** The drawer open on this page: any drawer by its path, or a school's planning drawer. */
  const [drawer, setDrawer] = useState<string | null>(planningDrawerOf(initialDrawer) ? null : initialDrawer || null);
  const [planning, setPlanning] = useState<PlanningDrawerLink | null>(() => planningDrawerOf(initialDrawer));
  /** The page's own dialog open as a sheet, by its key. */
  const [dialogKey, setDialogKey] = useState<string | null>(null);
  /** The rows ticked for the page's bar (PageSelection). */
  const [picked, setPicked] = useState<readonly string[]>([]);
  const [toast, setToast] = useState('');
  const scroller = useRef<ComponentRef<typeof ScrollView>>(null);
  const offset = useRef(0);
  /** Where the page's blocks start, under its header. */
  const blocksTop = useRef(0);

  const load = useCallback(async () => {
    const turn = ++asked.current;
    setIsBusy(true);
    setError('');
    const show = (answer: GetPageResponse, at: number) => {
      if (turn !== asked.current) return;
      if (answer.redirect) {
        onReplace(keepAnchor(answer.redirect, initialAnchor));
        return;
      }
      setData(answer);
      setKeptAt(at);
      setPicked([]);
      if (school && at === 0) {
        // Kept for the visit; a failure only means they are not kept today.
        void keepSchoolForms(school, answer).catch(() => undefined);
      }
      if (isFieldPage(path) && at === 0) void keepPageForms(path, answer).catch(() => undefined);
    };
    try {
      await askKept(pageName(path, query), GetPageResponseSchema, () => api.getPage(path, query), show, {
        refused: () => {
          if (turn === asked.current) setData(null);
        },
        isKeepable: (answer) => !answer.redirect && !answer.error,
      });
    } catch (cause) {
      if (cause instanceof ApiError && cause.code === 'unauthenticated') {
        await signOut();
        return;
      }
      if (cause instanceof ApiError && isNotDrawn(cause)) {
        // A form's address has no page of its own: it opens over the page it belongs to.
        const asked = new URLSearchParams(query).toString();
        const address = asked ? `${path}?${asked}` : path;
        const form = await api.getDrawer(address).catch(() => null);
        if (form?.drawer || form?.refusal) {
          onReplace(overItsPage(address));
        } else {
          setIsWebOnly(true);
        }
        return;
      }
      if (turn === asked.current) setError(describe(cause));
    } finally {
      if (turn === asked.current) setIsBusy(false);
    }
  }, [api, askKept, initialAnchor, keepPageForms, keepSchoolForms, onReplace, path, query, school, signOut]);

  useEffect(() => {
    void load();
  }, [load]);

  const openWeb = useCallback(
    (webPath: string) => void Linking.openURL(`${environment.identityUrl}${webPath}`),
    [environment.identityUrl],
  );

  const openLink = useCallback(
    (href: string, isDrawer = false) => {
      if (href.startsWith(DIALOG_HREF)) {
        setDialogKey(href.slice(DIALOG_HREF.length));
        return;
      }
      const url = new URL(href, `http://edify.local${path}`);
      if (isDrawer || isDrawerOnly(url.pathname)) {
        // A link inside an open drawer puts the new one in its place.
        const planned = planningDrawerOf(url.pathname + url.search);
        setPlanning(planned);
        setDrawer(planned ? null : url.pathname + url.search);
        return;
      }
      if (asksForFile(url.searchParams)) {
        openWeb(url.pathname + url.search);
        return;
      }
      const own = url.pathname.replace(/\/+$/, '') === path.replace(/\/+$/, '');
      if (own) {
        // The page's own tabs, filters and pagers: their link is the whole
        // query — but a link to a page number alone keeps the filters, as the
        // web's pager sends its filter form with it (hx-include).
        const next = Object.fromEntries(url.searchParams.entries());
        const keys = Object.keys(next);
        const isPageOnly = keys.length > 0 && keys.every((key) => key === 'page' || key.endsWith('_page'));
        setQuery((current) => (isPageOnly ? { ...current, ...next } : next));
        scroller.current?.scrollTo({ y: 0, animated: false });
        return;
      }
      const school = schoolOf(url.pathname);
      if (school) {
        onOpenSchool(school);
        return;
      }
      if (isNative(url.pathname)) {
        onOpen(url.pathname + url.search);
        return;
      }
      openWeb(webPageFor(url.pathname + url.search));
    },
    [isNative, onOpen, onOpenSchool, openWeb, path],
  );

  const filter = useCallback(
    (name: string, value: string, hidden: Readonly<Record<string, string>>) => {
      // As the filter form submits: every select's value and its hidden ones.
      const filters = data?.blocks.find((block) => block.kind.case === 'filters');
      const values =
        filters?.kind.case === 'filters'
          ? Object.fromEntries(filters.kind.value.filters.map((item) => [item.name, item.value]))
          : {};
      setQuery({ ...hidden, ...values, [name]: value });
    },
    [data],
  );

  const makeRoom = useCallback((pixels: number) => {
    scroller.current?.scrollTo({ y: offset.current + pixels, animated: false });
  }, []);

  const heldAnchor = useRef(initialAnchor);
  /** The page opens at the part its link named, and keeps to it while the page fills in, until it is touched. */
  const showAnchor = useCallback((y: number) => {
    // After this layout, when the blocks' own place is known too.
    requestAnimationFrame(() => {
      if (heldAnchor.current) {
        scroller.current?.scrollTo({ y: Math.max(0, blocksTop.current + y), animated: false });
      }
    });
  }, []);

  function trackScroll(event: NativeSyntheticEvent<NativeScrollEvent>) {
    offset.current = event.nativeEvent.contentOffset.y;
  }

  useEffect(() => {
    if (!toast) {
      return undefined;
    }
    const timer = setTimeout(() => setToast(''), TOAST_MS);
    return () => clearTimeout(timer);
  }, [toast]);

  const saved = useCallback(
    (message: string) => {
      setDrawer(null);
      setPlanning(null);
      setDialogKey(null);
      setToast(message);
      void load();
    },
    [load],
  );
  const picks = useMemo(
    () => ({
      isOn: Boolean(data?.selection),
      picked,
      set: (ids: readonly string[], isTicked: boolean) =>
        setPicked((now) => (isTicked ? [...new Set([...now, ...ids])] : now.filter((id) => !ids.includes(id)))),
    }),
    [data, picked],
  );
  // A page's form goes on to the page its save names (a file's preview), as the web does.
  const savedThen = useCallback(
    (message: string, redirect: string) => {
      const next = onwardFrom(path, redirect);
      if (next.startsWith(`${path}?`)) {
        // This page again with other filters: that reading is the one to show.
        setToast(message);
      } else {
        saved(message);
      }
      if (next) {
        openLink(next);
      }
    },
    [openLink, path, saved],
  );
  // A form the page shows itself saves with the page's path, then the page reloads.
  const formHost = useMemo(
    () => ({ path: data?.webPath || path, onSaved: savedThen, onOpenWeb: () => openWeb(webPageFor(path)) }),
    [data?.webPath, openWeb, path, savedThen],
  );

  if (isWebOnly) {
    const asked = new URLSearchParams(query).toString();
    return <WebOnlyScreen title={label || 'This page'} webPath={asked ? `${path}?${asked}` : path} />;
  }
  const openDialog = dialogKey ? data?.dialogs.find((dialog) => dialog.key === dialogKey) : undefined;
  const header = data?.header;
  // Export sits beside the title, as the page header's control does on a phone.
  const exportAction = header?.actions.find((action) => action.key === 'export');
  // Printing is the browser's; the app offers the rest.
  const buttons = header?.actions.filter((action) => action !== exportAction && action.key !== 'print') ?? [];
  return (
    <PageLinkContext.Provider value={openLink}>
      <PageFormContext.Provider value={formHost}>
        <PickContext.Provider value={picks}>
          <MakeRoomContext.Provider value={makeRoom}>
            <FormScroll
              ref={scroller}
              onScroll={trackScroll}
              onTouchStart={() => {
                heldAnchor.current = '';
              }}
              scrollEventThrottle={16}
              contentContainerStyle={styles.page}
              refreshControl={<RefreshControl refreshing={isBusy && data !== null} onRefresh={() => void load()} />}
            >
              {header?.backLabel ? (
                <Pressable onPress={() => openLink(header.backHref)} accessibilityRole="link" hitSlop={8} style={styles.back}>
                  <ChevronLeft size={14} color={colors.link} />
                  <Text style={[styles.backText, { color: colors.link }]}>{header.backLabel}</Text>
                </Pressable>
              ) : null}
              {header?.eyebrow ? <Text style={[styles.eyebrow, { color: colors.eyebrow }]}>{header.eyebrow}</Text> : null}
              <View style={styles.titleRow}>
                <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
                  {header?.title ?? ''}
                </Text>
                {exportAction ? <ExportButton action={exportAction} onPress={() => openLink(exportAction.href, exportAction.drawer)} /> : null}
              </View>
              {header?.description ? <Description text={header.description} /> : null}
              {header && (header.badges.length > 0 || buttons.length > 0) ? (
                <View style={styles.controls}>
                  {header.badges.map((badge, index) => (
                    <Badge key={badge.text} badge={badge} isWide={index === 0 && header.badges.length > 1} />
                  ))}
                  {buttons.map((action) => (
                    <ActionButton key={action.key + action.href} action={action} onPress={() => openLink(action.href, action.drawer)} />
                  ))}
                </View>
              ) : null}
              {data && data.tabs.length > 0 ? (
                <TabRail
                  tabs={data.tabs.map((tab) => ({ key: tab.key, label: tab.label, active: tab.active }))}
                  onPick={(tab) => setQuery((current) => ({ ...current, tab }))}
                />
              ) : null}
              {error && !(data && keptAt > 0 && isUnreached(error)) ? (
                <Text style={[styles.error, { color: colors.danger }]} accessibilityRole="alert">
                  {error}
                </Text>
              ) : null}
              <KeptNote at={data ? keptAt : 0} isFailed={error !== ''} />
              {data ? (
                <View
                  onLayout={(event) => {
                    blocksTop.current = event.nativeEvent.layout.y;
                  }}
                  style={{ opacity: isBusy && keptAt === 0 ? 0.6 : 1 }}
                >
                  <PageBlocksView blocks={data.blocks} onFilter={filter} isRaised={false} pagePath={path} anchor={initialAnchor} onAnchor={showAnchor} />
                </View>
              ) : error ? (
                school ? <KeptForms schoolId={school} /> : path === MY_PLAN && account ? <SavedSchools onOpenSchool={onOpenSchool} /> : null
              ) : (
                <PageSkeleton />
              )}
            </FormScroll>
            {drawer ? (
              <WebDrawer
                key={drawer}
                source={{ path: drawer }}
                onClose={() => setDrawer(null)}
                onSaved={(message, redirect) => {
                  // An export's file opens where the web downloads it.
                  if (redirect && drawer.split('?')[0]?.endsWith('/export-drawer')) {
                    openWeb(redirect);
                  }
                  saved(message);
                }}
                onUnavailable={() => {
                  // A drawer the app does not draw yet opens on the web.
                  setDrawer(null);
                  openWeb(webPageFor(drawer));
                }}
              />
            ) : null}
            {openDialog ? (
              <Drawer title={openDialog.title} onClose={() => setDialogKey(null)}>
                <PageBlocksView blocks={openDialog.blocks} onFilter={filter} />
              </Drawer>
            ) : null}
            {planning ? (
              <PlanningDrawer
                schoolId={planning.schoolId}
                kind={planning.kind}
                onClose={() => setPlanning(null)}
                onSaved={saved}
                onOpenWeb={(webPath) => {
                  setPlanning(null);
                  openWeb(webPath);
                }}
              />
            ) : null}
            {data?.selection && picked.length > 0 && !drawer ? (
              <SelectionBar
                selection={data.selection}
                count={picked.length}
                onAction={(action) => setDrawer(selectionPath(action, picked))}
                onClear={() => setPicked([])}
              />
            ) : null}
            {toast ? (
              <View
                style={[styles.toast, { backgroundColor: colors.successSoft, borderColor: colors.success }]}
                accessibilityRole="alert"
                accessibilityLiveRegion="polite"
              >
                <Text style={[styles.toastText, { color: colors.success }]}>{toast}</Text>
              </View>
            ) : null}
          </MakeRoomContext.Provider>
        </PickContext.Provider>
      </PageFormContext.Provider>
    </PageLinkContext.Provider>
  );
}

function ExportButton({ action, onPress }: { readonly action: PageAction; readonly onPress: () => void }) {
  const { colors } = useTheme();
  return (
    <Pressable
      onPress={onPress}
      accessibilityRole="button"
      accessibilityLabel={`${action.label} to Excel`}
      style={[styles.export, { borderColor: colors.outlineBorder, backgroundColor: colors.raised }]}
    >
      <Download size={14} color={colors.textSubtle} />
      <Text style={[styles.exportText, { color: colors.text }]}>{action.label}</Text>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  // Compact (owner, 2026-11-20): 8pt between the header's parts, as the web.
  page: { paddingHorizontal: 16, paddingTop: 14, paddingBottom: 32, gap: 8 },
  back: { flexDirection: 'row', alignItems: 'center', gap: 4, alignSelf: 'flex-start' },
  backText: { fontFamily: fonts.semibold, fontSize: 12, textTransform: 'uppercase' },
  eyebrow: { fontFamily: fonts.semibold, fontSize: 11, lineHeight: 14, textTransform: 'uppercase', letterSpacing: 0.4 },
  titleRow: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', gap: 12 },
  title: { flexShrink: 1, fontFamily: fonts.bold, fontSize: 20, lineHeight: 24 },
  controls: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 6 },
  export: { flexDirection: 'row', alignItems: 'center', gap: 6, height: 32, borderWidth: 1, borderRadius: radius.sm, paddingHorizontal: 12 },
  exportText: { fontFamily: fonts.semibold, fontSize: 12 },
  error: { fontFamily: fonts.medium, fontSize: 13 },
  toast: { position: 'absolute', left: 16, right: 16, bottom: 16, borderWidth: 1, borderRadius: 12, padding: 12 },
  toastText: { fontFamily: fonts.semibold, fontSize: 13 },
});
