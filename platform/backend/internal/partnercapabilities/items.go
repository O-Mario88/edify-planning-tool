package partnercapabilities

import (
	"fmt"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The tick lists of the forms that record what a partner organisation does
// (_region_picker.html and _capability_picker.html). Each is one field, so
// every box keeps its words on the phone and the web.

func field(f *screensv1.DrawerField) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
}

func note(text string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: "info"}}}
}

// RegionsItem is the regions' tick list, with those selected ticked.
func RegionsItem(regions, selected []string) *screensv1.DrawerItem {
	if len(regions) == 0 {
		return note("No regions are set up yet. Add the organisation now and record its regions once they are.")
	}
	options := make([]*screensv1.DrawerOption, len(regions))
	for i, region := range regions {
		options[i] = &screensv1.DrawerOption{Value: region, Label: region}
	}
	return field(&screensv1.DrawerField{Name: "region_names", Label: "Regions", Kind: "checklist", Value: strings.Join(selected, ","),
		Help: "Tick every region it works in.", Options: options})
}

// Items draws one list of interventions and one of activities, with those
// given ticked. An activity under two interventions is one box, which names
// its interventions on its second line.
func Items(groups []Group, interventions, codes []string) []*screensv1.DrawerItem {
	groupOptions := make([]*screensv1.DrawerOption, 0, len(groups))
	var activities []*screensv1.DrawerOption
	under := map[string][]string{}
	for _, group := range groups {
		groupOptions = append(groupOptions, &screensv1.DrawerOption{Value: group.Key, Label: group.Label, Detail: activityCount(len(group.Activities))})
		for _, activity := range group.Activities {
			if _, seen := under[activity.Code]; !seen {
				activities = append(activities, &screensv1.DrawerOption{Value: activity.Code, Label: activity.Name})
			}
			under[activity.Code] = append(under[activity.Code], group.Label)
		}
	}
	for _, activity := range activities {
		activity.Detail = strings.Join(under[activity.GetValue()], " · ")
	}
	var items []*screensv1.DrawerItem
	if len(groupOptions) > 0 {
		items = append(items, field(&screensv1.DrawerField{Name: "ssa_interventions", Label: "Interventions", Kind: "checklist",
			Value: strings.Join(interventions, ","), Options: groupOptions}))
	}
	if len(activities) == 0 {
		return append(items, note("The activity catalogue has nothing a partner may deliver yet. Add the organisation now and record what it does once the catalogue does."))
	}
	return append(items, field(&screensv1.DrawerField{Name: "activity_codes", Label: "Activities", Kind: "checklist",
		Value: strings.Join(codes, ","), Options: activities}))
}

func activityCount(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 activity"
	}
	return fmt.Sprintf("%d activities", n)
}

// Selected is selected_capabilities: what was ticked, kept only where the
// catalogue still offers it. An activity ticked under no ticked
// intervention covers its first one, as ticking it does on the web form.
func Selected(groups []Group, interventions, codes []string) (keptInterventions, keptCodes []string) {
	keptInterventions, keptCodes = []string{}, []string{}
	for _, key := range interventions {
		if slices.ContainsFunc(groups, func(g Group) bool { return g.Key == key }) && !slices.Contains(keptInterventions, key) {
			keptInterventions = append(keptInterventions, key)
		}
	}
	for _, code := range codes {
		if slices.Contains(keptCodes, code) {
			continue
		}
		first, covered := "", false
		for _, g := range groups {
			if slices.ContainsFunc(g.Activities, func(a Activity) bool { return a.Code == code }) {
				if first == "" {
					first = g.Key
				}
				covered = covered || slices.Contains(keptInterventions, g.Key)
			}
		}
		if first == "" {
			continue
		}
		keptCodes = append(keptCodes, code)
		if !covered {
			keptInterventions = append(keptInterventions, first)
		}
	}
	return keptInterventions, keptCodes
}
