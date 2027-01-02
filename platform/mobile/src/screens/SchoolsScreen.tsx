/**
 * School Directory: the web app's phone directory (templates/pages/schools/
 * index.html and partials/schools/*), drawn natively from the same
 * view-model, with the same rows, order, counts, filters and row actions.
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ComponentRef, RefObject } from 'react';
import {
  ActivityIndicator,
  FlatList,
  Keyboard,
  Linking,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  View,
  useWindowDimensions,
} from 'react-native';
import type { NativeScrollEvent, NativeSyntheticEvent } from 'react-native';
import { ChevronDown, ChevronUp, Download, Plus, Search, X } from 'lucide-react-native';

import { KeptNote } from '../offline/KeptNote';
import { useOffline } from '../offline/OfflineContext';
import { GetSchoolDirectoryResponseSchema } from '../gen/edify/screens/v1/school_directory_pb';
import { ApiError } from '../api/connect';
import { describe, useSession } from '../auth/SessionContext';
import type {
  DirectoryRowAction,
  DirectorySchool,
  GetSchoolDirectoryResponse,
} from '../gen/edify/screens/v1/school_directory_pb';
import { fonts, radius, useTheme } from '../theme';
import { Dropdown, MakeRoomContext, MenuList, menuHeight, useDropdown } from '../ui/Dropdown';
import type { MenuEntry } from '../ui/Dropdown';
import { IN_ROW, PAGE_GUTTERS, inRowFor } from '../ui/page/filterRow';
import { rowAction, tickedForm } from '../ui/page/schoolActions';
import { PlanningDrawer } from '../ui/planning/PlanningDrawer';
import { Select } from '../ui/Select';
import { WebDrawer } from '../ui/WebDrawer';
import { AddToClusterDrawer, AddToProjectDrawer, BulkClusterDrawer, BulkProjectDrawer } from './SchoolActionDrawers';
import { SchoolRow, TickBox } from './SchoolRow';

const TOAST_MS = 4000;
const KEYBOARD_TRIES = 8;
const KEYBOARD_WAIT_MS = 250;
const BLUR_MS = 50;

/**
 * Starts typing in a field once it has been drawn. While a page is still
 * arriving Android can give the field the cursor and no keyboard, or neither,
 * so there it is asked again until the keyboard is up. The answer stops the asking.
 */
function openKeyboard(field: RefObject<ComponentRef<typeof TextInput> | null>): () => void {
  let tries = 0;
  const again = () => {
    if (!field.current || Keyboard.isVisible() || ++tries >= KEYBOARD_TRIES) return;
    // A field that already has the cursor does nothing when it is given it.
    field.current.blur();
    timer = setTimeout(() => {
      field.current?.focus();
      timer = setTimeout(again, KEYBOARD_WAIT_MS);
    }, BLUR_MS);
  };
  let timer = setTimeout(() => {
    field.current?.focus();
    if (Platform.OS === 'android') timer = setTimeout(again, KEYBOARD_WAIT_MS);
  }, 0);
  return () => clearTimeout(timer);
}

const DIRECTORY_EXPORT = '/exports/school_directory';
const ADD_SCHOOL = '/schools/create-drawer';

const EXPORT_FORMATS = [
  { key: 'xlsx', label: 'Export to Excel (.xlsx)' },
  { key: 'csv', label: 'Export to CSV (.csv)' },
] as const;
/** The most extra views the page offers (the More views menu). */
const MAX_VIEWS = 6;
/** The More filters panel: four labelled selects (272 x 282 on the web). */
const MORE_FILTERS_WIDTH = 272;
const MORE_FILTERS_HEIGHT = 344;

/** The page's own query parameters. */
interface Query {
  readonly q: string;
  readonly fy: string;
  readonly district: string;
  readonly subCounty: string;
  readonly schoolType: string;
  readonly clusterStatus: string;
  readonly projectStatus: string;
  readonly gap: string;
  readonly tab: string;
  readonly page: number;
}

const DEFAULT_QUERY: Query = {
  q: '',
  fy: '',
  district: '',
  subCounty: '',
  schoolType: '',
  clusterStatus: '',
  projectStatus: '',
  gap: '',
  tab: 'all',
  page: 1,
};

const EMPTY_STATES: Readonly<Record<string, string>> = {
  registry_empty: 'No schools have been uploaded yet.',
  scope_empty: 'No schools are assigned to you yet.',
  no_matches: 'No school matches these filters.',
};

/** The list's search, filters and page. */
export interface SchoolListState {
  readonly query: Query;
  readonly isSearching: boolean;
}

interface SchoolsScreenProps {
  /** The list as the person left it to open a school. */
  readonly kept: RefObject<SchoolListState | null>;
  /** Changes each time the top bar's search button is pressed. */
  readonly searchSignal: number;
  /** The press was answered: coming back to the list does not search again. */
  readonly onSearching: () => void;
  /** Open a school's profile (its name is a link, as on the web). */
  readonly onOpenSchool: (schoolId: string) => void;
}

export function SchoolsScreen({ kept, searchSignal, onSearching, onOpenSchool }: SchoolsScreenProps) {
  const { api, environment, signOut } = useSession();
  const { colors } = useTheme();
  const { width } = useWindowDimensions();
  const searchField = useRef<ComponentRef<typeof TextInput>>(null);
  /** Leaving the page ends the asking for its keyboard. */
  const stopAsking = useRef<() => void>(() => undefined);
  useEffect(() => () => stopAsking.current(), []);
  const [query, setQuery] = useState<Query>(() => kept.current?.query ?? DEFAULT_QUERY);
  const [draft, setDraft] = useState(query.q);
  const [data, setData] = useState<GetSchoolDirectoryResponse | null>(null);
  const [isBusy, setIsBusy] = useState(false);
  const { askKept } = useOffline();
  const [keptAt, setKeptAt] = useState(0);
  const asked = useRef(0);
  const [error, setError] = useState('');
  const [openId, setOpenId] = useState<string | null>(null);
  const exportMenu = useDropdown(menuHeight(EXPORT_FORMATS.length));
  const viewsMenu = useDropdown(menuHeight(MAX_VIEWS, 'compact'));
  const moreFilters = useDropdown(MORE_FILTERS_HEIGHT);
  const list = useRef<FlatList<DirectorySchool>>(null);
  const scrollOffset = useRef(0);
  // The page searches from the top bar's search button, as on the web.
  const [isSearching, setIsSearching] = useState(() => kept.current?.isSearching ?? false);
  useEffect(() => {
    kept.current = { query, isSearching };
  }, [kept, query, isSearching]);
  const [drawer, setDrawer] = useState<{ kind: 'cluster' | 'project' | 'schedule'; schoolId: string } | null>(null);
  /** Any other form over the list, by its path. */
  const [form, setForm] = useState('');
  /** Whether the reader's role may take the list away as a file. */
  const [mayExport, setMayExport] = useState(false);
  // The ticked schools (record ids), for the bulk bar. A new page or filter clears them, as on the web.
  const [selected, setSelected] = useState<readonly string[]>([]);
  const [bulk, setBulk] = useState<'cluster' | 'project' | null>(null);
  const [toast, setToast] = useState('');

  const load = useCallback(async () => {
    const turn = ++asked.current;
    const show = (answer: GetSchoolDirectoryResponse, at: number) => {
      if (turn !== asked.current) return;
      setData(answer);
      setKeptAt(at);
    };
    setIsBusy(true);
    setError('');
    try {
      await askKept(`schools:${JSON.stringify(query)}`, GetSchoolDirectoryResponseSchema, () => api.getSchoolDirectory(query), show, {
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
  }, [api, askKept, query, signOut]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    setSelected([]);
  }, [query]);

  useEffect(() => {
    // Not drawn when it cannot be asked: the file itself asks again.
    api.getOpenable([DIRECTORY_EXPORT]).then(
      (open) => setMayExport(open.length > 0),
      () => setMayExport(false),
    );
  }, [api]);

  useEffect(() => {
    if (searchSignal > 0) {
      setIsSearching(true);
      stopAsking.current();
      stopAsking.current = openKeyboard(searchField);
      onSearching();
    }
  }, [searchSignal, onSearching]);

  /** Change filters; every change goes back to the first page, as the page does. */
  function update(change: Partial<Query>) {
    setOpenId(null);
    setQuery((current) => ({ ...current, page: 1, ...change }));
  }

  function clearFilters() {
    setDraft('');
    setQuery({ ...DEFAULT_QUERY, tab: query.tab });
  }

  useEffect(() => {
    if (!toast) {
      return undefined;
    }
    const timer = setTimeout(() => setToast(''), TOAST_MS);
    return () => clearTimeout(timer);
  }, [toast]);

  /** A bulk save: the web's confirmation, with any skipped schools named. */
  function handleBulkSaved(message: string, warnings: readonly string[]) {
    setBulk(null);
    setSelected([]);
    setToast([message, ...warnings].join(' '));
    void load();
  }

  function toggleSelected(schoolId: string) {
    setSelected((current) =>
      current.includes(schoolId) ? current.filter((id) => id !== schoolId) : [...current, schoolId],
    );
  }

  /** A drawer saved: show the web's confirmation and redraw the list. */
  function handleSaved(message: string) {
    setDrawer(null);
    setToast(message);
    void load();
  }

  /** Open a path of the web app (a file is fetched there). */
  function openWeb(path: string) {
    void Linking.openURL(`${environment.identityUrl}${path}`);
  }

  /** Scroll the list up so a dropdown near the foot has room to drop down. */
  const makeRoom = useCallback((pixels: number) => {
    list.current?.scrollToOffset({ offset: scrollOffset.current + pixels, animated: false });
  }, []);

  function trackScroll(event: NativeSyntheticEvent<NativeScrollEvent>) {
    scrollOffset.current = event.nativeEvent.contentOffset.y;
  }

  /** A row's Actions menu: every form opens here, as on the web. */
  function rowActions(school: DirectorySchool): readonly MenuEntry[] {
    return school.actions.map((action: DirectoryRowAction) => ({
      key: action.key,
      label: action.label,
      reason: action.enabled ? undefined : action.reason,
      isDisabled: !action.enabled,
      onPress: () => {
        const opens = rowAction(action.key, school);
        if (opens.kind === 'form') setForm(opens.path);
        else if (opens.kind === 'profile') onOpenSchool(opens.schoolId);
        else setDrawer({ kind: opens.kind, schoolId: opens.schoolId });
      },
    }));
  }

  const filters = data?.filters;
  const tabs = data?.tabs ?? [];
  const activeTab = tabs.find((tab) => tab.key === (data?.activeTab ?? query.tab)) ?? tabs[0];
  const otherTabs = tabs.filter((tab) => tab.key !== activeTab?.key);
  const total = Number(data?.page?.total ?? 0n);
  const totalPages = data?.page?.totalPages ?? 1;
  const hasFilters =
    query.q !== '' ||
    query.district !== '' ||
    query.subCounty !== '' ||
    query.schoolType !== '' ||
    query.clusterStatus !== '' ||
    query.projectStatus !== '' ||
    query.gap !== '';
  const schools = data?.schools ?? [];
  const isPageSelected = schools.length > 0 && schools.every((school) => selected.includes(school.id));
  // On a phone two filters stay in the row, so a value is read whole; the
  // sub-county, once a district is chosen, goes under More.
  const hasThree = inRowFor(width - PAGE_GUTTERS) === IN_ROW;
  const moreCount = [
    hasThree ? '' : query.subCounty,
    query.schoolType,
    query.clusterStatus,
    query.projectStatus,
    query.gap,
  ].filter(Boolean).length;

  const header = (
    <View>
      <Text style={[styles.eyebrow, { color: colors.eyebrow }]}>Schools & Field</Text>
      <Text style={[styles.title, { color: colors.text }]} accessibilityRole="header">
        School Directory
      </Text>
      <View style={styles.headerButtons}>
        {data?.canAddSchool ? (
          <Pressable
            onPress={() => setForm(ADD_SCHOOL)}
            accessibilityRole="button"
            accessibilityLabel="Add School"
            style={[styles.button, { backgroundColor: colors.primary }]}
          >
            <Plus size={16} color={colors.primaryInk} />
            <Text style={[styles.buttonText, { color: colors.primaryInk }]}>Add School</Text>
          </Pressable>
        ) : null}
        {mayExport ? (
          <Pressable
            ref={exportMenu.triggerRef}
            onPress={exportMenu.toggle}
            accessibilityRole="button"
            accessibilityLabel="Export"
            accessibilityState={{ expanded: exportMenu.isOpen }}
            style={[
              styles.button,
              styles.buttonOutline,
              {
                borderColor: exportMenu.isOpen ? colors.primary : colors.border,
                backgroundColor: exportMenu.isOpen ? colors.primarySoft : colors.surface,
              },
            ]}
          >
            <Download size={16} color={colors.text} />
            <Text style={[styles.buttonText, { color: colors.text }]}>Export</Text>
            {exportMenu.isOpen ? (
              <ChevronUp size={14} color={colors.text} />
            ) : (
              <ChevronDown size={14} color={colors.text} />
            )}
          </Pressable>
        ) : null}
      </View>
      <Text style={[styles.description, { color: colors.textMuted }]}>
        Manage uploaded schools, ownership, clustering, SSA readiness, and planning status.
      </Text>

      {isSearching ? (
      <View style={[styles.search, { borderColor: colors.border, backgroundColor: colors.surface }]}>
        <Search size={16} color={colors.textSubtle} />
        <TextInput
          ref={searchField}
          style={[styles.searchInput, { color: colors.text }]}
          value={draft}
          onChangeText={setDraft}
          onSubmitEditing={() => update({ q: draft.trim() })}
          returnKeyType="search"
          placeholder="Search schools, School IDs, districts, sub-counties…"
          placeholderTextColor={colors.textSubtle}
          autoCorrect={false}
          autoCapitalize="none"
          accessibilityLabel="Search schools"
        />
        <Pressable
          onPress={() => {
            setDraft('');
            setIsSearching(false);
            update({ q: '' });
          }}
          accessibilityRole="button"
          accessibilityLabel="Close search"
          hitSlop={10}
        >
          <X size={16} color={colors.textMuted} />
        </Pressable>
      </View>
      ) : null}

      {filters ? (
        <View style={styles.filterRow}>
          <View style={styles.filter}>
            <Text style={[styles.filterLabel, { color: colors.textMuted }]} numberOfLines={1}>
              Fiscal year
            </Text>
            <Select
              variant="filter"
              label="Fiscal year"
              value={filters.fy}
              choices={filters.fyOptions}
              placeholder="Current"
              onChange={(fy) => update({ fy })}
            />
          </View>
          <View style={styles.filter}>
            <Text style={[styles.filterLabel, { color: colors.textMuted }]}>District</Text>
            <Select
              variant="filter"
              label="District"
              value={filters.district}
              choices={filters.districts}
              placeholder="All"
              onChange={(district) => update({ district, subCounty: '' })}
            />
          </View>
          {hasThree ? (
            <View style={styles.filter}>
              <Text style={[styles.filterLabel, { color: colors.textMuted }]} numberOfLines={1}>
                Sub-county
              </Text>
              <Select
                variant="filter"
                label="Sub-county"
                value={filters.subCounty}
                choices={filters.district ? filters.subCounties : []}
                placeholder={filters.district ? 'All' : 'Choose district'}
                isDisabled={!filters.district}
                onChange={(subCounty) => update({ subCounty })}
              />
            </View>
          ) : null}
          <Pressable
            ref={moreFilters.triggerRef}
            onPress={moreFilters.toggle}
            accessibilityRole="button"
            accessibilityLabel={`More filters${moreCount ? `, ${moreCount} set` : ''}`}
            accessibilityState={{ expanded: moreFilters.isOpen }}
            style={[
              styles.moreButton,
              {
                borderColor: moreFilters.isOpen ? colors.primary : colors.border,
                backgroundColor: moreFilters.isOpen ? colors.surface : colors.raised,
              },
            ]}
          >
            <Text style={[styles.moreText, { color: moreFilters.isOpen ? colors.link : colors.text }]}>
              More{moreCount ? ` ${moreCount}` : ''}
            </Text>
            {moreFilters.isOpen ? (
              <ChevronUp size={14} color={colors.link} />
            ) : (
              <ChevronDown size={14} color={colors.text} />
            )}
          </Pressable>
          <Pressable
            onPress={clearFilters}
            disabled={!hasFilters}
            accessibilityRole="button"
            accessibilityLabel="Clear filters"
            style={[styles.clear, { borderColor: colors.border, backgroundColor: colors.raised, opacity: hasFilters ? 1 : 0.5 }]}
          >
            <X size={16} color={colors.text} />
          </Pressable>
        </View>
      ) : null}

      <View style={[styles.cardTop, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
        <View style={[styles.segments, { backgroundColor: colors.surfaceMuted }]}>
          {activeTab ? (
            <View style={[styles.segment, styles.segmentActive, { backgroundColor: colors.segmentActive }]}>
              <Text style={styles.segmentActiveText} numberOfLines={1}>
                {activeTab.label}
              </Text>
              <Text style={styles.segmentActiveText}>{activeTab.count.toLocaleString()}</Text>
            </View>
          ) : null}
          {otherTabs.length > 0 ? (
            <Pressable
              ref={viewsMenu.triggerRef}
              onPress={viewsMenu.toggle}
              accessibilityRole="button"
              accessibilityLabel={`More views, ${otherTabs.length}`}
              accessibilityState={{ expanded: viewsMenu.isOpen }}
              style={styles.segment}
            >
              <Text style={[styles.segmentText, { color: colors.text }]}>More</Text>
              <View style={[styles.countBubble, { backgroundColor: colors.border }]}>
                <Text style={[styles.segmentText, { color: colors.text }]}>{otherTabs.length}</Text>
              </View>
              {viewsMenu.isOpen ? <ChevronUp size={14} color={colors.text} /> : <ChevronDown size={14} color={colors.text} />}
            </Pressable>
          ) : null}
        </View>
        <View style={[styles.listbar, styles.listbarRow, { borderTopColor: colors.raisedBorder }]}>
          {data && !data.readOnly && data.schools.length > 0 ? (
            <Pressable
              onPress={() =>
                setSelected(isPageSelected ? [] : data.schools.map((school) => school.id))
              }
              accessibilityRole="checkbox"
              accessibilityState={{ checked: isPageSelected }}
              accessibilityLabel="Select page"
              style={styles.selectPage}
            >
              <TickBox isChecked={isPageSelected} />
              <Text style={[styles.selectText, { color: colors.text }]}>Select page</Text>
            </Pressable>
          ) : null}
          {data && keptAt > 0 ? (
            <KeptNote at={keptAt} isFailed={error !== ''} />
          ) : error ? (
            <Text style={[styles.error, { color: colors.danger }]} accessibilityRole="alert">
              {error}
            </Text>
          ) : data ? (
            <Text style={[styles.listed, { color: colors.textSubtle }]}>
              {total.toLocaleString()} {total === 1 ? 'school' : 'schools'} listed
            </Text>
          ) : (
            <ActivityIndicator color={colors.primary} accessibilityLabel="Loading schools" />
          )}
        </View>
        {selected.length > 0 ? (
          <View
            style={[styles.bulkBar, { borderTopColor: colors.raisedBorder, backgroundColor: colors.primarySoft }]}
            accessibilityLiveRegion="polite"
          >
            <Text style={[styles.bulkCount, { color: colors.text }]}>{selected.length} selected</Text>
            <View style={styles.bulkButtons}>
              <BulkButton label="Assign cluster" onPress={() => setBulk('cluster')} />
              <BulkButton label="Assign project" onPress={() => setBulk('project')} />
              {data?.programForm ? (
                <BulkButton
                  label="Add to EdTech program"
                  onPress={() => setForm(tickedForm(data.programForm, selected))}
                />
              ) : null}
              <BulkButton
                label="Match staff"
                onPress={() => setForm(tickedForm('/schools/bulk-match-staff', selected))}
              />
              {data?.mayTransferSchool ? (
                <BulkButton
                  label="Reassign owner"
                  onPress={() => setForm(tickedForm('/schools/bulk-transfer-owner', selected))}
                />
              ) : null}
              <BulkButton label="Clear" onPress={() => setSelected([])} />
            </View>
          </View>
        ) : null}
      </View>
    </View>
  );


  return (
    <>
      <MakeRoomContext.Provider value={makeRoom}>
      <FlatList
        ref={list}
        onScroll={trackScroll}
        scrollEventThrottle={16}
        data={schools}
        keyExtractor={(school) => school.id}
        renderItem={({ item, index }) => (
          <SchoolRow
            school={item}
            isOpen={openId === item.id}
            isLast={index === schools.length - 1}
            canAct={!data?.readOnly}
            isSelected={selected.includes(item.id)}
            onSelect={() => toggleSelected(item.id)}
            onToggle={() => setOpenId((current) => (current === item.id ? null : item.id))}
            actions={rowActions(item)}
            onOpen={data?.mayOpenProfile ? () => onOpenSchool(item.id) : undefined}
          />
        )}
        ListHeaderComponent={header}
        contentContainerStyle={styles.list}
        keyboardShouldPersistTaps="handled"
        ListEmptyComponent={
          isBusy ? (
            <View style={[styles.empty, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
              <ActivityIndicator color={colors.primary} accessibilityLabel="Loading schools" />
            </View>
          ) : (
            <View style={[styles.empty, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
              <Text style={[styles.emptyText, { color: colors.textMuted }]}>
                {EMPTY_STATES[data?.emptyState ?? ''] ?? 'No schools to show.'}
              </Text>
            </View>
          )
        }
        ListFooterComponent={
          totalPages > 1 ? (
            <View style={styles.pager}>
              <Pressable
                onPress={() => setQuery((current) => ({ ...current, page: current.page - 1 }))}
                disabled={query.page <= 1 || isBusy}
                accessibilityRole="button"
                accessibilityLabel="Previous page"
                style={[styles.pageButton, { borderColor: colors.borderStrong, opacity: query.page <= 1 ? 0.4 : 1 }]}
              >
                <Text style={[styles.pageText, { color: colors.text }]}>Previous</Text>
              </Pressable>
              <Text style={[styles.pageLabel, { color: colors.textMuted }]}>
                Page {data?.page?.page ?? query.page} of {totalPages}
              </Text>
              <Pressable
                onPress={() => setQuery((current) => ({ ...current, page: current.page + 1 }))}
                disabled={query.page >= totalPages || isBusy}
                accessibilityRole="button"
                accessibilityLabel="Next page"
                style={[
                  styles.pageButton,
                  { borderColor: colors.borderStrong, opacity: query.page >= totalPages ? 0.4 : 1 },
                ]}
              >
                <Text style={[styles.pageText, { color: colors.text }]}>Next</Text>
              </Pressable>
            </View>
          ) : undefined
        }
      />

      </MakeRoomContext.Provider>

      <Dropdown
        anchor={viewsMenu.anchor}
        onClose={viewsMenu.close}
        align="end"
        minWidth={176}
        panelStyle={[styles.viewsPanel, { backgroundColor: colors.surface }]}
        contentStyle={styles.menuContent}
        accessibilityLabel="School directory views"
      >
        <MenuList
          variant="compact"
          onClose={viewsMenu.close}
          items={otherTabs.map((tab) => ({
            key: tab.key,
            label: tab.label,
            count: tab.count.toLocaleString(),
            onPress: () => update({ tab: tab.key }),
          }))}
        />
      </Dropdown>

      <Dropdown
        anchor={exportMenu.anchor}
        onClose={exportMenu.close}
        align="start"
        minWidth={176}
        contentStyle={styles.menuContent}
        accessibilityLabel="Export"
      >
        <MenuList
          onClose={exportMenu.close}
          items={EXPORT_FORMATS.map((format) => ({
            key: format.key,
            label: format.label,
            onPress: () => openWeb(`/schools?export=${format.key}`),
          }))}
        />
      </Dropdown>

      {drawer?.kind === 'cluster' ? (
        <AddToClusterDrawer schoolId={drawer.schoolId} onClose={() => setDrawer(null)} onSaved={handleSaved} />
      ) : null}
      {drawer?.kind === 'project' ? (
        <AddToProjectDrawer schoolId={drawer.schoolId} onClose={() => setDrawer(null)} onSaved={handleSaved} />
      ) : null}
      {drawer?.kind === 'schedule' ? (
        <PlanningDrawer
          schoolId={drawer.schoolId}
          kind="schedule"
          onClose={() => setDrawer(null)}
          onSaved={handleSaved}
          onOpenWeb={(path) => {
            setDrawer(null);
            openWeb(path);
          }}
        />
      ) : null}
      {form ? (
        <WebDrawer
          source={{ path: form }}
          onClose={() => setForm('')}
          onSaved={(message) => {
            setForm('');
            setSelected([]);
            setToast(message);
            void load();
          }}
        />
      ) : null}
      {bulk === 'cluster' && data ? (
        <BulkClusterDrawer
          schoolIds={selected}
          clusters={data.bulkClusters}
          onClose={() => setBulk(null)}
          onSaved={handleBulkSaved}
        />
      ) : null}
      {bulk === 'project' && data ? (
        <BulkProjectDrawer
          schoolIds={selected}
          projects={data.bulkProjects}
          programForm={data.programForm}
          projectsOf={(id) => data.schools.find((school) => school.id === id)?.projectIds ?? []}
          onClose={() => setBulk(null)}
          onSaved={handleBulkSaved}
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

      {filters ? (
        <Dropdown
          anchor={moreFilters.anchor}
          onClose={moreFilters.close}
          align="end"
          width={MORE_FILTERS_WIDTH}
          panelStyle={styles.morePanel}
          contentStyle={styles.moreContent}
          accessibilityLabel="More filters"
        >
          {[
            ...(hasThree || !filters.district
              ? []
              : [
                  {
                    label: 'Sub-county',
                    value: filters.subCounty,
                    choices: filters.subCounties,
                    placeholder: 'All',
                    key: 'subCounty',
                  },
                ]),
            {
              label: 'Partner type',
              value: filters.schoolType,
              choices: filters.schoolTypes,
              placeholder: 'All',
              key: 'schoolType',
            },
            {
              label: 'Cluster status',
              value: filters.clusterStatus,
              choices: filters.clusterStatuses,
              placeholder: 'All',
              key: 'clusterStatus',
            },
            {
              label: 'Missing detail',
              value: filters.gap,
              choices: filters.gaps,
              placeholder: 'All schools',
              key: 'gap',
            },
            {
              label: 'Project status',
              value: filters.projectStatus,
              choices: filters.projectStatuses,
              placeholder: 'All',
              key: 'projectStatus',
            },
          ].map((field) => (
            <View key={field.key} style={styles.moreField}>
              <Text style={[styles.moreLabel, { color: colors.textMuted }]}>{field.label}</Text>
              <Select
                variant="filter"
                label={field.label}
                value={field.value}
                choices={field.choices}
                placeholder={field.placeholder}
                onChange={(value) => update({ [field.key]: value } as Partial<Query>)}
              />
            </View>
          ))}
        </Dropdown>
      ) : null}
    </>
  );
}

function BulkButton({ label, onPress }: { readonly label: string; readonly onPress: () => void }) {
  const { colors } = useTheme();
  return (
    <Pressable
      onPress={onPress}
      accessibilityRole="button"
      accessibilityLabel={label}
      style={[styles.bulkButton, { borderColor: colors.borderStrong, backgroundColor: colors.raised }]}
    >
      <Text style={[styles.bulkButtonText, { color: colors.text }]}>{label}</Text>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  list: { paddingHorizontal: 20, paddingTop: 16, paddingBottom: 28 },
  eyebrow: { fontFamily: fonts.semibold, fontSize: 13, textTransform: 'uppercase' },
  title: { fontFamily: fonts.bold, fontSize: 20, lineHeight: 23, marginTop: 10 },
  headerButtons: { flexDirection: 'row', gap: 8, marginTop: 10 },
  button: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    height: 40,
    borderRadius: radius.sm,
    paddingHorizontal: 14,
  },
  buttonOutline: { borderWidth: 1 },
  buttonText: { fontFamily: fonts.semibold, fontSize: 13 },
  description: { fontFamily: fonts.regular, fontSize: 13, lineHeight: 19.5, marginTop: 10 },
  search: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    height: 40,
    borderWidth: 1,
    borderRadius: radius.sm,
    paddingHorizontal: 12,
    marginTop: 16,
  },
  searchInput: { flex: 1, fontFamily: fonts.regular, fontSize: 13, paddingVertical: 0 },
  filterRow: { flexDirection: 'row', alignItems: 'flex-end', gap: 6, marginTop: 20 },
  filter: { flex: 1, gap: 4 },
  filterLabel: { fontFamily: fonts.medium, fontSize: 12 },
  moreButton: {
    height: 32,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    borderWidth: 1,
    borderRadius: radius.sm,
    paddingHorizontal: 10,
  },
  moreText: { fontFamily: fonts.bold, fontSize: 12 },
  clear: { width: 32, height: 32, alignItems: 'center', justifyContent: 'center', borderWidth: 1, borderRadius: radius.sm },
  cardTop: {
    marginTop: 16,
    borderWidth: 1,
    borderBottomWidth: 0,
    borderTopLeftRadius: radius.lg,
    borderTopRightRadius: radius.lg,
    paddingTop: 16,
  },
  segments: {
    flexDirection: 'row',
    alignItems: 'center',
    alignSelf: 'flex-start',
    marginHorizontal: 16,
    marginBottom: 16,
    borderRadius: radius.sm - 2,
  },
  segment: { height: 36, flexDirection: 'row', alignItems: 'center', gap: 8, paddingHorizontal: 12 },
  segmentActive: { borderTopLeftRadius: radius.sm - 2, borderBottomLeftRadius: radius.sm - 2, minWidth: 150, justifyContent: 'center', gap: 16 },
  segmentActiveText: { fontFamily: fonts.bold, fontSize: 12, color: '#ffffff' },
  segmentText: { fontFamily: fonts.semibold, fontSize: 12 },
  countBubble: { borderRadius: radius.pill, paddingHorizontal: 7, paddingVertical: 1 },
  listbar: { borderTopWidth: 1, paddingHorizontal: 16, paddingVertical: 14 },
  listbarRow: { flexDirection: 'row', alignItems: 'center', gap: 14 },
  selectPage: { flexDirection: 'row', alignItems: 'center', gap: 8, minHeight: 32 },
  selectText: { fontFamily: fonts.semibold, fontSize: 13 },
  bulkBar: { borderTopWidth: 1, paddingHorizontal: 16, paddingVertical: 10, gap: 8 },
  bulkCount: { fontFamily: fonts.bold, fontSize: 13 },
  bulkButtons: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  bulkButton: { minHeight: 36, justifyContent: 'center', borderWidth: 1, borderRadius: radius.sm, paddingHorizontal: 12 },
  bulkButtonText: { fontFamily: fonts.semibold, fontSize: 12 },
  listed: { fontFamily: fonts.medium, fontSize: 12, textTransform: 'uppercase' },
  error: { fontFamily: fonts.medium, fontSize: 13 },
  empty: { borderWidth: 1, borderBottomLeftRadius: radius.lg, borderBottomRightRadius: radius.lg, padding: 20 },
  emptyText: { fontFamily: fonts.regular, fontSize: 13, textAlign: 'center' },
  pager: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', marginTop: 16 },
  pageButton: { minHeight: 40, justifyContent: 'center', borderWidth: 1, borderRadius: radius.sm, paddingHorizontal: 14 },
  pageText: { fontFamily: fonts.semibold, fontSize: 13 },
  pageLabel: { fontFamily: fonts.medium, fontSize: 12 },
  toast: { position: 'absolute', left: 16, right: 16, bottom: 16, borderWidth: 1, borderRadius: radius.md, padding: 12 },
  toastText: { fontFamily: fonts.semibold, fontSize: 13 },
  menuContent: { padding: 4 },
  viewsPanel: { borderRadius: 10 },
  morePanel: { borderRadius: 16 },
  moreContent: { padding: 14, gap: 12 },
  moreField: { gap: 6 },
  moreLabel: { fontFamily: fonts.medium, fontSize: 12 },
});
