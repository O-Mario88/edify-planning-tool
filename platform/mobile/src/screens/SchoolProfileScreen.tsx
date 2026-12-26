/**
 * A school's profile (School 360): the page the web renders for the same
 * person (pages/schools/detail.html), drawn natively — its back link, title,
 * badges and buttons, its tab rail, and the open tab's blocks.
 *
 * Links stay inside the profile where the page itself only switches tab,
 * year or period; another school's profile opens natively; everything else
 * opens on the web. Add to Project opens the native drawer; the page's other
 * buttons open the profile on the web, where their drawers are.
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ComponentRef } from 'react';
import { ActivityIndicator, Linking, Pressable, ScrollView, StyleSheet, Text, View } from 'react-native';
import type { NativeScrollEvent, NativeSyntheticEvent } from 'react-native';
import { ChevronLeft } from 'lucide-react-native';

import { KeptNote } from '../offline/KeptNote';
import { useOffline } from '../offline/OfflineContext';
import { GetSchoolProfileResponseSchema } from '../gen/edify/screens/v1/school_profile_pb';
import { ApiError } from '../api/connect';
import { describe, useSession } from '../auth/SessionContext';
import { SchoolLoanHistory, canSeeSchoolLoans } from './loans/SchoolLoanHistory';
import { LocationCard } from './route/LocationCard';
import { KeptForms } from '../offline/KeptForms';
import { LocationPanel } from '../offline/LocationPanel';
import { useCachedSchool } from '../offline/useCachedSchool';
import { SchoolVisitPrompt } from '../offline/VisitPrompt';
import type { PageAction } from '../gen/edify/screens/v1/page_pb';
import type { GetSchoolProfileResponse } from '../gen/edify/screens/v1/school_profile_pb';
import { isEdTechPage } from '../nativePages';
import { asksForFile, isDrawerOnly, planningDrawerOf } from '../ui/page/pageLinks';
import type { PlanningDrawerLink } from '../ui/page/pageLinks';
import { fonts, useTheme } from '../theme';
import { MakeRoomContext } from '../ui/Dropdown';
import { PageBlocksView } from '../ui/page/PageBlocksView';
import { ActionButton, Badge, Description, TabRail } from '../ui/page/PageHeaderParts';
import { PageLinkContext } from '../ui/page/shared';
import { WebDrawer } from '../ui/WebDrawer';
import { PlanningDrawer } from '../ui/planning/PlanningDrawer';
import { AddToProjectDrawer } from './SchoolActionDrawers';

interface ProfileQuery {
  readonly tab: string;
  readonly fy: string;
  readonly period: string;
}

const START: ProfileQuery = { tab: '', fy: '', period: '' };
/** What the profile's own links may change without leaving it. */
const PROFILE_KEYS: readonly string[] = ['tab', 'fy', 'period'];
const TOAST_MS = 4000;

/** The profile's drawers the app draws from the web's own (WebDrawer), by
 * the end of the path the page's button opens. */
const WEB_DRAWERS: readonly (readonly [string, string])[] = [
  ['/edit-drawer', 'edit'],
  ['/close-drawer', 'close'],
  ['/ssa-entry', 'ssa-entry'],
];

interface SchoolProfileScreenProps {
  /** The school's record id. */
  readonly schoolId: string;
  readonly onBack: () => void;
  /** The back link's words when the profile was opened from somewhere else (a field route). */
  readonly backLabel?: string;
  /** Opens the route planner (Location & Directions' Find Nearby Schools). */
  readonly onOpenRoute?: (url: string) => void;
  /** Open another school's profile (a link on this one). */
  readonly onOpenSchool: (schoolId: string) => void;
  /** Opens a page the app draws itself. */
  readonly onOpen: (url: string) => void;
  /** Whether the app draws a web path itself. */
  readonly isNative: (path: string) => boolean;
}

export function SchoolProfileScreen({
  schoolId,
  onBack,
  onOpen,
  onOpenSchool,
  isNative,
  backLabel,
  onOpenRoute,
}: SchoolProfileScreenProps) {
  const { api, environment, signOut, state } = useSession();
  const activeRole = state.status === 'signedIn' ? state.session.activeRole : '';
  const { colors } = useTheme();
  const [query, setQuery] = useState<ProfileQuery>(START);
  const [data, setData] = useState<GetSchoolProfileResponse | null>(null);
  const [error, setError] = useState('');
  const cached = useCachedSchool(schoolId);
  const { askKept } = useOffline();
  const [keptAt, setKeptAt] = useState(0);
  const asked = useRef(0);
  const [isBusy, setIsBusy] = useState(false);
  const [isProjectOpen, setIsProjectOpen] = useState(false);
  const [webDrawer, setWebDrawer] = useState<string | null>(null);
  const [planningDrawer, setPlanningDrawer] = useState<PlanningDrawerLink | null>(null);
  /** Any other form of the page, by its path. */
  const [form, setForm] = useState('');
  const [toast, setToast] = useState('');
  const scroller = useRef<ComponentRef<typeof ScrollView>>(null);
  const offset = useRef(0);

  const load = useCallback(async () => {
    const turn = ++asked.current;
    const show = (answer: GetSchoolProfileResponse, at: number) => {
      if (turn !== asked.current) return;
      setData(answer);
      setKeptAt(at);
    };
    setIsBusy(true);
    setError('');
    try {
      await askKept(`school:${schoolId}:${JSON.stringify(query)}`, GetSchoolProfileResponseSchema, () => api.getSchoolProfile({ schoolId, ...query }), show, {
        refused: () => {
          if (turn === asked.current) setData(null);
        },
      });
    } catch (cause) {
      if (cause instanceof ApiError && cause.code === 'unauthenticated') {
        await signOut();
        return;
      }
      if (turn === asked.current) setError(describe(cause));
    } finally {
      if (turn === asked.current) setIsBusy(false);
    }
  }, [api, askKept, query, schoolId, signOut]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!toast) {
      return undefined;
    }
    const timer = setTimeout(() => setToast(''), TOAST_MS);
    return () => clearTimeout(timer);
  }, [toast]);

  const openWeb = useCallback(
    (path: string) => void Linking.openURL(`${environment.identityUrl}${path}`),
    [environment.identityUrl],
  );

  const openLink = useCallback(
    (href: string, isDrawer = false) => {
      const url = new URL(href, 'http://edify.local');
      const own = data?.webPath ?? `/schools/${schoolId}`;
      const params = url.searchParams;
      const keys = [...params.keys()];
      if (url.pathname === own && keys.every((key) => PROFILE_KEYS.includes(key))) {
        setQuery((current) => ({
          tab: params.get('tab') ?? current.tab,
          fy: params.get('fy') ?? current.fy,
          period: params.get('period') ?? current.period,
        }));
        scroller.current?.scrollTo({ y: 0, animated: false });
        return;
      }
      const school = /^\/schools\/([^/]+)$/.exec(url.pathname);
      if (school && school[1] !== 'closed' && keys.length === 0) {
        onOpenSchool(decodeURIComponent(school[1]));
        return;
      }
      const planned = planningDrawerOf(href);
      if (planned) {
        // From inside a form (a core school's menu), it takes the form's place.
        setForm('');
        setPlanningDrawer(planned);
        return;
      }
      if (isDrawer || isDrawerOnly(url.pathname)) {
        setForm(url.pathname + url.search);
        return;
      }
      if (asksForFile(url.searchParams)) {
        openWeb(url.pathname + url.search);
        return;
      }
      if (isEdTechPage(url.pathname) || isNative(url.pathname)) {
        onOpen(url.pathname + url.search);
        return;
      }
      openWeb(url.pathname + url.search);
    },
    [data?.webPath, isNative, onOpen, onOpenSchool, openWeb, schoolId],
  );

  const makeRoom = useCallback((pixels: number) => {
    scroller.current?.scrollTo({ y: offset.current + pixels, animated: false });
  }, []);

  function runAction(action: PageAction) {
    if (action.href.endsWith('/assign-to-project')) {
      setIsProjectOpen(true);
      return;
    }
    const drawer = WEB_DRAWERS.find(([ending]) => action.href.split('?')[0].endsWith(ending));
    if (drawer) {
      setWebDrawer(drawer[1]);
      return;
    }
    const planned = planningDrawerOf(action.href);
    if (planned) {
      setPlanningDrawer(planned);
      return;
    }
    // The page's other forms, by their own address.
    if (action.drawer) {
      setForm(action.href);
      return;
    }
    openLink(action.href);
  }

  function trackScroll(event: NativeSyntheticEvent<NativeScrollEvent>) {
    offset.current = event.nativeEvent.contentOffset.y;
  }

  const header = data?.header;
  return (
    <PageLinkContext.Provider value={openLink}>
      <MakeRoomContext.Provider value={makeRoom}>
        <ScrollView
          ref={scroller}
          onScroll={trackScroll}
          scrollEventThrottle={16}
          contentContainerStyle={styles.page}
          keyboardShouldPersistTaps="handled"
          // The Report location form sits at the foot of the profile: a
          // focused field scrolls above the keyboard (iOS; Android resizes).
          automaticallyAdjustKeyboardInsets
        >
          <Pressable onPress={onBack} accessibilityRole="link" hitSlop={8} style={styles.back}>
            <ChevronLeft size={14} color={colors.link} />
            <Text style={[styles.backText, { color: colors.link }]}>{backLabel || header?.backLabel || 'Back to School Directory'}</Text>
          </Pressable>
          {data && header ? (
            <>
              <View>
                <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
                  {header.title}
                </Text>
                <Description text={header.description} />
              </View>
              <SchoolVisitPrompt schoolId={schoolId} />
              <View style={styles.controls}>
                {header.badges.map((badge, index) => (
                  <Badge key={badge.text} badge={badge} isWide={index === 0} />
                ))}
                {header.actions.map((action) => (
                  <ActionButton key={action.key} action={action} onPress={() => runAction(action)} />
                ))}
              </View>
              <TabRail
                tabs={data.tabs.map((tab) => ({ key: tab.key, label: tab.label, active: tab.active }))}
                onPick={(tab) => setQuery((current) => ({ ...current, tab }))}
              />
              <KeptNote at={keptAt} isFailed={error !== ''} />
              {isBusy && keptAt === 0 ? <ActivityIndicator color={colors.primary} accessibilityLabel="Loading" /> : null}
              {error ? (
                <Text style={[styles.error, { color: colors.danger }]} accessibilityRole="alert">
                  {error}
                </Text>
              ) : null}
              <PageBlocksView
                blocks={data.blocks}
                onFilter={(name, value) => setQuery((current) => ({ ...current, [name]: value }))}
              />
              {!query.tab || query.tab === 'overview' ? <LocationCard schoolId={schoolId} onOpenRoute={onOpenRoute} /> : null}
              {canSeeSchoolLoans(activeRole) && (!query.tab || query.tab === 'overview') ? (
                <SchoolLoanHistory schoolId={schoolId} />
              ) : null}
            </>
          ) : error && cached ? (
            // No connection: the phone's own copy of the school, with Capture.
            <>
              <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
                {cached.name}
              </Text>
              <Text style={[styles.error, { color: colors.textMuted }]}>
                School ID {cached.code || '—'} · {cached.district || 'No district'} · Offline: showing what this phone saved.
              </Text>
              <SchoolVisitPrompt schoolId={schoolId} />
              <LocationPanel school={cached} />
              <KeptForms schoolId={cached.schoolId} />
            </>
          ) : error ? (
            <Text style={[styles.error, { color: colors.danger }]} accessibilityRole="alert">
              {error}
            </Text>
          ) : (
            <ActivityIndicator color={colors.primary} accessibilityLabel="Loading the school's profile" />
          )}
        </ScrollView>
        {isProjectOpen ? (
          <AddToProjectDrawer
            schoolId={schoolId}
            onClose={() => setIsProjectOpen(false)}
            onSaved={(message) => {
              setIsProjectOpen(false);
              setToast(message);
              void load();
            }}
          />
        ) : null}
        {webDrawer ? (
          <WebDrawer
            source={{ schoolId, kind: webDrawer }}
            onClose={() => setWebDrawer(null)}
            onSaved={(message, redirect) => {
              setWebDrawer(null);
              // The school left the reader's portfolio: the web goes back to
              // the directory, and so does the app.
              if (redirect.split('?')[0] === '/schools') {
                onBack();
                return;
              }
              setToast(message);
              void load();
            }}
          />
        ) : null}
        {form ? (
          <WebDrawer
            key={form}
            source={{ path: form }}
            onClose={() => setForm('')}
            onSaved={(message) => {
              setForm('');
              setToast(message);
              void load();
            }}
          />
        ) : null}
        {planningDrawer ? (
          <PlanningDrawer
            schoolId={planningDrawer.schoolId}
            kind={planningDrawer.kind}
            onClose={() => setPlanningDrawer(null)}
            onSaved={(message) => {
              setPlanningDrawer(null);
              setToast(message);
              void load();
            }}
            onOpenWeb={(path) => {
              setPlanningDrawer(null);
              openWeb(path);
            }}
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
    </PageLinkContext.Provider>
  );
}

/** "School ID: 1286", the value bold as the page sets it. */
const styles = StyleSheet.create({
  page: { paddingHorizontal: 16, paddingTop: 20, paddingBottom: 32, gap: 16 },
  back: { flexDirection: 'row', alignItems: 'center', gap: 4, alignSelf: 'flex-start' },
  backText: { fontFamily: fonts.semibold, fontSize: 12, textTransform: 'uppercase' },
  title: { fontFamily: fonts.bold, fontSize: 20, lineHeight: 23 },
  controls: { flexDirection: 'row', flexWrap: 'wrap', alignItems: 'center', gap: 8 },
  error: { fontFamily: fonts.medium, fontSize: 13 },
  toast: { position: 'absolute', left: 16, right: 16, bottom: 16, borderWidth: 1, borderRadius: 12, padding: 12 },
  toastText: { fontFamily: fonts.semibold, fontSize: 13 },
});
