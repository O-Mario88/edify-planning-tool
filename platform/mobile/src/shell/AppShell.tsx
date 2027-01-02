/**
 * The app frame: Edify's top bar and bottom navigation, as on the web app's
 * phone layout. The bottom bar's destinations and icons are the reader's own,
 * built by the existing application for their role.
 */
import type { ReactNode } from 'react';
import { Pressable, ScrollView, StyleSheet, Text, View } from 'react-native';
import { Bell, Menu, MessageCircleMore, Moon, Search, Sun } from 'lucide-react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import type { NavItem } from '../gen/edify/screens/v1/navigation_pb';
import { fonts, radius, sizes, spacing, type, useTheme } from '../theme';
import { entryOf } from './menu';
import { SvgIcon } from '../ui/SvgIcon';
import type { Unread } from '../api/edifyApi';
import { BackArea } from './back';
import { badgeCount, unreadName } from './badge';

/** The path that stands for the menu behind "More". */
export const MENU_URL = 'app:menu';

const ICON_SIZE = 22;
const TOPBAR_ICON = 20;
const ACTIVE_MARK_WIDTH = 42;

interface AppShellProps {
  readonly bottom: readonly NavItem[];
  /** The menu's entries: the open one's pages are tabs over the page. */
  readonly entries?: readonly NavItem[];
  /** The path being shown, or MENU_URL. */
  readonly activeUrl: string;
  readonly onOpen: (url: string, label: string) => void;
  readonly initials: string;
  readonly onSearch: () => void;
  /** Messages and Notifications in the top bar; a Cluster Leader has neither. */
  readonly hasInbox?: boolean;
  readonly unread?: Unread;
  /** A short status in the top bar (offline, captures waiting to sync) and where it leads. */
  readonly status?: { readonly label: string; readonly url: string; readonly isWarning: boolean } | null;
  /** Goes back a page (Android's Back, the iPhone's edge swipe); null on the first page. */
  readonly onBack: (() => void) | null;
  readonly children: ReactNode;
}

function pathOf(url: string): string {
  return url.split(/[?#]/)[0].replace(/\/+$/, '') || '/';
}

export function AppShell({ bottom, entries = [], activeUrl, onOpen, initials, onSearch, hasInbox = true, unread, status = null, onBack, children }: AppShellProps) {
  const { colors, isDark, toggle } = useTheme();
  const insets = useSafeAreaInsets();
  const active = pathOf(activeUrl);
  // A page of an entry marks that entry; a page of no entry marks its own tab.
  const entry = entries.some((item) => item.pages.length > 1) ? entryOf(entries, active) : null;
  const marked = (item: NavItem) => (entry ? item.url === entry.url : pathOf(item.url) === active);
  const inBar = bottom.some(marked);
  const pages = entry && entry.pages.length > 1 ? entry.pages : [];

  return (
    <View style={[styles.frame, { backgroundColor: colors.bg }]}>
      <View
        style={[
          styles.topbar,
          {
            paddingTop: insets.top,
            height: sizes.topbar + insets.top,
            backgroundColor: colors.topbar,
            borderBottomColor: colors.border,
          },
        ]}
      >
        <Pressable
          onPress={onSearch}
          style={[styles.round, { backgroundColor: colors.primary }]}
          accessibilityRole="button"
          accessibilityLabel="Search"
        >
          <Search size={18} color={colors.primaryInk} />
        </Pressable>
        <View style={styles.topbarRight}>
          {status ? (
            <Pressable
              onPress={() => onOpen(status.url, 'Offline schools & sync')}
              style={[styles.status, { backgroundColor: status.isWarning ? '#fff7ed' : colors.surfaceMuted, borderColor: status.isWarning ? '#f59e0b' : colors.border }]}
              accessibilityRole="button"
              accessibilityLabel={status.label}
            >
              <Text
                style={[styles.statusText, { color: status.isWarning ? '#92400e' : colors.textMuted }]}
                numberOfLines={1}
                adjustsFontSizeToFit
                minimumFontScale={0.75}
              >
                {status.label}
              </Text>
            </Pressable>
          ) : null}
          {hasInbox ? (
            <>
              <Pressable
                onPress={() => onOpen('/messages', 'Messages')}
                style={styles.control}
                accessibilityRole="button"
                accessibilityLabel={unreadName('Messages', unread?.messages ?? 0)}
              >
                <MessageCircleMore size={TOPBAR_ICON} color={colors.textMuted} />
                <UnreadBadge count={unread?.messages ?? 0} />
              </Pressable>
              <Pressable
                onPress={() => onOpen('/notifications', 'Notification centre')}
                style={styles.control}
                accessibilityRole="button"
                accessibilityLabel={unreadName('Notifications', unread?.notifications ?? 0)}
              >
                <Bell size={TOPBAR_ICON} color={colors.textMuted} />
                <UnreadBadge count={unread?.notifications ?? 0} />
              </Pressable>
            </>
          ) : null}
          <Pressable
            onPress={toggle}
            style={styles.control}
            accessibilityRole="button"
            accessibilityLabel={isDark ? 'Switch to light theme' : 'Switch to dark theme'}
          >
            {isDark ? (
              <Sun size={TOPBAR_ICON} color={colors.textMuted} />
            ) : (
              <Moon size={TOPBAR_ICON} color={colors.textMuted} />
            )}
          </Pressable>
          <Pressable
            onPress={() => onOpen(MENU_URL, 'More')}
            style={[styles.round, { backgroundColor: colors.primary }]}
            accessibilityRole="button"
            accessibilityLabel="Your account"
          >
            <Text style={[styles.initials, { color: colors.primaryInk }]}>{initials}</Text>
          </Pressable>
        </View>
      </View>

      {pages.length > 0 ? (
        <ScrollView
          horizontal
          showsHorizontalScrollIndicator={false}
          accessibilityRole="tablist"
          style={[styles.pages, { backgroundColor: colors.card, borderBottomColor: colors.border }]}
        >
          {pages.map((page) => {
            const isOpen = pathOf(page.url) === active;
            return (
              <Pressable
                key={page.url}
                onPress={() => onOpen(page.url, page.label)}
                style={[styles.page, isOpen && { borderBottomColor: colors.primary }]}
                accessibilityRole="tab"
                accessibilityState={{ selected: isOpen }}
              >
                <Text style={[styles.pageLabel, { color: isOpen ? colors.primary : colors.textMuted }]}>{page.label}</Text>
              </Pressable>
            );
          })}
        </ScrollView>
      ) : null}

      <View style={styles.content}>
        <BackArea onBack={onBack}>{children}</BackArea>
      </View>

      <View
        accessibilityRole="tablist"
        style={[
          styles.bottomNav,
          {
            paddingBottom: insets.bottom,
            height: sizes.bottomNav + insets.bottom,
            backgroundColor: colors.card,
            borderTopColor: colors.border,
          },
        ]}
      >
        {bottom.map((item) => {
          const isActive = marked(item);
          const tint = isActive ? colors.primary : colors.textMuted;
          return (
            <Pressable
              key={item.url}
              onPress={() => onOpen(item.url, item.label)}
              style={styles.tab}
              accessibilityRole="tab"
              accessibilityLabel={item.label}
              accessibilityState={{ selected: isActive }}
            >
              <View style={[styles.activeMark, isActive && { backgroundColor: colors.primary }]} />
              <SvgIcon xml={item.iconSvg} size={ICON_SIZE} color={tint} />
              <Text
                style={[styles.tabLabel, { color: tint }]}
                numberOfLines={1}
                adjustsFontSizeToFit
                minimumFontScale={0.75}
              >
                {item.label}
              </Text>
            </Pressable>
          );
        })}
        <Pressable
          onPress={() => onOpen(MENU_URL, 'More')}
          style={styles.tab}
          accessibilityRole="tab"
          accessibilityLabel="More"
          accessibilityState={{ selected: !inBar }}
        >
          <View style={[styles.activeMark, !inBar && { backgroundColor: colors.primary }]} />
          <Menu size={ICON_SIZE} color={inBar ? colors.textMuted : colors.primary} />
          <Text style={[styles.tabLabel, { color: inBar ? colors.textMuted : colors.primary }]}>More</Text>
        </Pressable>
      </View>
    </View>
  );
}

function UnreadBadge({ count }: { readonly count: number }) {
  const { colors } = useTheme();
  const text = badgeCount(count);
  if (!text) return null;
  return (
    <View style={[styles.badge, { backgroundColor: colors.danger, borderColor: colors.topbar }]} pointerEvents="none">
      <Text style={styles.badgeText} maxFontSizeMultiplier={1.2}>
        {text}
      </Text>
    </View>
  );
}

const styles = StyleSheet.create({
  badge: { position: 'absolute', top: 2, right: 0, minWidth: 18, height: 18, borderRadius: 9, borderWidth: 1, paddingHorizontal: 3, alignItems: 'center', justifyContent: 'center' },
  badgeText: { fontFamily: fonts.bold, fontSize: 10, lineHeight: 13, color: '#ffffff' },
  status: { borderWidth: 1, borderRadius: 999, paddingHorizontal: 10, minHeight: 32, justifyContent: 'center', maxWidth: 140 },
  statusText: { fontFamily: fonts.semibold, fontSize: 12 },
  frame: { flex: 1 },
  topbar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: spacing.lg,
    borderBottomWidth: 1,
  },
  topbarRight: { flexDirection: 'row', alignItems: 'center', gap: spacing.xs },
  control: { width: sizes.control, height: sizes.control, alignItems: 'center', justifyContent: 'center' },
  round: {
    width: sizes.control,
    height: sizes.control,
    borderRadius: radius.pill,
    alignItems: 'center',
    justifyContent: 'center',
  },
  initials: { fontFamily: fonts.semibold, fontSize: type.body },
  content: { flex: 1 },
  pages: { flexGrow: 0, borderBottomWidth: 1, paddingHorizontal: 8 },
  page: { minHeight: 44, justifyContent: 'center', paddingHorizontal: 12, borderBottomWidth: 3, borderBottomColor: 'transparent' },
  pageLabel: { fontFamily: fonts.semibold, fontSize: type.body },
  bottomNav: { flexDirection: 'row', borderTopWidth: 1 },
  tab: { flex: 1, alignItems: 'center', justifyContent: 'center', gap: 2 },
  activeMark: {
    position: 'absolute',
    top: 0,
    height: 2,
    width: ACTIVE_MARK_WIDTH,
    backgroundColor: 'transparent',
  },
  tabLabel: { fontFamily: fonts.semibold, fontSize: type.body },
});
