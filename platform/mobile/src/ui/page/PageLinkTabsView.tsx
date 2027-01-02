/**
 * Tabs that are links (My Plan's This Week … This FY) as the web draws them
 * on a phone: the segment rail with two tabs showing — the first and the
 * open one — the rest under "More n", and the link beside the rail (Open
 * Calendar, a square calendar button).
 */
import { Pressable, ScrollView, StyleSheet, Text, View, useWindowDimensions } from 'react-native';
import { CalendarDays, ChevronDown, ChevronUp } from 'lucide-react-native';

import type { PageLinkTabs } from '../../gen/edify/screens/v1/page_pb';
import { fonts, radius, useTheme } from '../../theme';
import { Dropdown, MenuList, menuHeight, useDropdown } from '../Dropdown';
import { PAGE_GUTTERS } from './filterRow';
import { railTabs } from './pageLinks';
import { tabCount } from './presentBlocks';
import { usePageLink } from './shared';

/** More, its count and its arrow. */
const MORE_ROOM = 104;
/** The square button beside the rail, and the gap before it. */
const BESIDE_ROOM = 44;

/** A tab's words, without a count of nothing at their end ("My Work 0"). */
function words(label: string): string {
  const read = tabCount(label);
  return read.count ? `${read.label} ${read.count}` : read.label;
}

export function PageLinkTabsView({ tabs }: { readonly tabs: PageLinkTabs }) {
  return tabs.scrolls ? <SectionStrip tabs={tabs} /> : <Rail tabs={tabs} />;
}

/** A workspace's sibling pages: its name, then every page in a strip that
 * scrolls sideways (partials/_section_nav.html). */
function SectionStrip({ tabs }: { readonly tabs: PageLinkTabs }) {
  const { colors } = useTheme();
  const openLink = usePageLink();
  return (
    // The tabs' segment shape (owner, 2026-11-20): one bordered rail with
    // straight dividers and curved ends, scrolling sideways when long; a
    // count at a tab's end is its badge ("My activities 8").
    <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.strip}>
      {tabs.label ? <Text style={[styles.stripLabel, { color: colors.textSubtle }]}>{tabs.label}</Text> : null}
      <View style={[styles.rail, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]}>
        {tabs.tabs.map((tab, index) => {
          const { label, count } = tabCount(tab.label);
          const divided = index > 0 && !tab.active && !tabs.tabs[index - 1]?.active;
          return (
            <Pressable
              key={tab.href}
              onPress={() => openLink(tab.href)}
              accessibilityRole="link"
              accessibilityState={{ selected: tab.active }}
              style={[
                styles.stripLink,
                index === 0 && styles.first,
                index === tabs.tabs.length - 1 && styles.last,
                tab.active && { backgroundColor: colors.segmentActive },
                divided && { borderLeftWidth: 1, borderLeftColor: colors.border },
              ]}
            >
              <Text style={[styles.tabText, tab.active ? styles.tabOn : { color: colors.text }]}>{label}</Text>
              {count ? (
                <View style={[styles.count, { backgroundColor: tab.active ? 'rgba(255,255,255,0.22)' : colors.border }]}>
                  <Text style={[styles.countText, { color: tab.active ? '#ffffff' : colors.text }]}>{count}</Text>
                </View>
              ) : null}
            </Pressable>
          );
        })}
      </View>
    </ScrollView>
  );
}

function Rail({ tabs }: { readonly tabs: PageLinkTabs }) {
  const { colors } = useTheme();
  const openLink = usePageLink();
  const { width } = useWindowDimensions();
  // The page's sides, More with its count, and the button beside the rail.
  const { shown, rest } = railTabs(tabs.tabs, width - PAGE_GUTTERS - MORE_ROOM - (tabs.beside ? BESIDE_ROOM : 0));
  const more = useDropdown(menuHeight(rest.length, 'compact'));
  return (
    <View style={styles.row}>
      <View style={[styles.rail, { backgroundColor: colors.raised, borderColor: colors.raisedBorder }]} accessibilityRole="tablist">
        {shown.map((tab, index) => (
          <Pressable
            key={tab.href}
            onPress={() => openLink(tab.href)}
            accessibilityRole="tab"
            accessibilityState={{ selected: tab.active }}
            style={[
              styles.tab,
              styles.gives,
              tab.active && { backgroundColor: colors.segmentActive },
              index === 0 && styles.first,
            ]}
          >
            <Text
              style={[styles.tabText, tab.active ? styles.tabOn : { color: colors.text }]}
              numberOfLines={1}
              adjustsFontSizeToFit
              minimumFontScale={0.75}
            >
              {words(tab.label)}
            </Text>
          </Pressable>
        ))}
        {rest.length > 0 ? (
          <Pressable
            ref={more.triggerRef}
            onPress={more.toggle}
            accessibilityRole="button"
            accessibilityLabel={`More tabs, ${rest.length}`}
            accessibilityState={{ expanded: more.isOpen }}
            style={styles.tab}
          >
            <View style={styles.moreLine}>
              <Text style={[styles.tabText, { color: colors.text }]}>More</Text>
              <View style={[styles.count, { backgroundColor: colors.border }]}>
                <Text style={[styles.countText, { color: colors.text }]}>{rest.length}</Text>
              </View>
              {more.isOpen ? <ChevronUp size={14} color={colors.text} /> : <ChevronDown size={14} color={colors.text} />}
            </View>
          </Pressable>
        ) : null}
      </View>
      {tabs.beside ? (
        <Pressable
          onPress={() => tabs.beside && openLink(tabs.beside.href)}
          accessibilityRole="button"
          accessibilityLabel={tabs.beside.label}
          style={[styles.beside, { backgroundColor: colors.primary }]}
        >
          <CalendarDays size={16} color={colors.primaryInk} />
        </Pressable>
      ) : null}
      <Dropdown
        anchor={more.anchor}
        onClose={more.close}
        align="end"
        minWidth={176}
        panelStyle={styles.panel}
        contentStyle={styles.menu}
        accessibilityLabel="More tabs"
      >
        <MenuList
          variant="compact"
          onClose={more.close}
          items={rest.map((tab) => ({ key: tab.href, label: words(tab.label), onPress: () => openLink(tab.href) }))}
        />
      </Dropdown>
    </View>
  );
}

const styles = StyleSheet.create({
  strip: { alignItems: 'center', gap: 6 },
  stripLabel: { fontFamily: fonts.semibold, fontSize: 11, textTransform: 'uppercase', letterSpacing: 0.4, marginRight: 4 },
  stripLink: { height: 36, flexDirection: 'row', alignItems: 'center', gap: 6, paddingHorizontal: 10 },
  last: { borderTopRightRadius: radius.sm - 1, borderBottomRightRadius: radius.sm - 1 },
  row: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', gap: 8 },
  rail: { flexDirection: 'row', alignItems: 'center', flexShrink: 1, borderWidth: 1, borderRadius: radius.sm },
  tab: { height: 36, paddingHorizontal: 16, justifyContent: 'center' },
  // On a small phone the tabs give way, so More stays on the screen.
  gives: { flexShrink: 1, minWidth: 0, paddingHorizontal: 12 },
  first: { borderTopLeftRadius: radius.sm - 1, borderBottomLeftRadius: radius.sm - 1 },
  tabText: { fontFamily: fonts.semibold, fontSize: 12 },
  tabOn: { fontFamily: fonts.bold, color: '#ffffff' },
  moreLine: { flexDirection: 'row', alignItems: 'center', gap: 6 },
  count: { borderRadius: radius.pill, paddingHorizontal: 7, paddingVertical: 1 },
  countText: { fontFamily: fonts.semibold, fontSize: 12 },
  beside: { width: 36, height: 32, borderRadius: radius.sm, alignItems: 'center', justifyContent: 'center' },
  panel: { borderRadius: 10 },
  menu: { padding: 4 },
});
