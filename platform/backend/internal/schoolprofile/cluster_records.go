package schoolprofile

import (
	"context"
	"sort"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// clusterTable is profile_records._cluster_tables: the sessions the scope's
// clusters held in the year, or each member school's attendance at them. A
// cluster's figures are the whole cluster's, wherever its schools are.
func (s *Service) clusterTable(ctx context.Context, pr *scopeProfile, l lens, what string, today time.Time) (scopeRecordTable, error) {
	lines := pr.clusterRows(pr.book)
	names, ids := map[string]string{}, []string{}
	for _, c := range lines {
		names[c.id] = c.name
		ids = append(ids, c.id)
	}
	held, schools, err := s.clusterCards.Attendance(ctx, ids, l.fy, today.Format(time.DateOnly))
	if err != nil {
		return scopeRecordTable{}, err
	}
	cluster := func(id string) *screensv1.PageCell { return recText(names[id], clusterPrefix+id) }
	rate := func(v *int) *screensv1.PageCell {
		if v == nil {
			return recText("", "")
		}
		return recText(strconv.Itoa(*v)+"%", "")
	}
	if what == "cluster_sessions" {
		sort.SliceStable(held, func(a, b int) bool { return held[a].HeldOn > held[b].HeldOn })
		t := scopeRecordTable{key: "cluster-sessions", title: "Sessions held", columns: [][2]string{{"Held On", "date"}, {"Session", ""}, {"Cluster", ""},
			{"Schools Invited", "num"}, {"Schools Attending", "num"}, {"Attendance", "num"}, {"Teachers", "num"}, {"School Leaders", "num"}}}
		for _, x := range held {
			t.rows = append(t.rows, []*screensv1.PageCell{recDate(dayOf(x.HeldOn), ""), recText(x.Name, "/activities/"+x.ID), cluster(x.Cluster),
				recNum(x.Invited), recNum(x.Attended), rate(x.Rate), recNum(x.Teachers), recNum(x.Leaders)})
		}
		return t, nil
	}
	absent := what == "cluster_absent"
	t := scopeRecordTable{key: "cluster-attendance", title: "Attendance at cluster sessions, school by school", columns: [][2]string{{"Cluster", ""},
		{"School ID", ""}, {"School", ""}, {"Invited", "num"}, {"Attended", "num"}, {"Attendance", "num"}, {"Teachers", "num"}, {"School Leaders", "num"},
		{"Last Attended", "date"}, {"Standing", ""}}}
	var invited, attended, teachers, leaders int
	for _, x := range schools {
		if absent && !x.Drifting {
			continue
		}
		invited, attended, teachers, leaders = invited+x.Invited, attended+x.Attended, teachers+x.Teachers, leaders+x.Leaders
		t.rows = append(t.rows, []*screensv1.PageCell{cluster(x.Cluster), recText(x.Code, ""), recText(x.Name, schoolPrefix+x.ID), recNum(x.Invited),
			recNum(x.Attended), rate(x.Rate), recNum(x.Teachers), recNum(x.Leaders), recDate(dayOf(x.LastAttended), ""), {Text: x.Standing, Tone: x.Tone}})
	}
	if absent {
		t.title = "Schools absent from sessions in a row"
		return t, nil
	}
	t.total = []string{"Total", "", "", intcomma(invited), intcomma(attended), "", intcomma(teachers), intcomma(leaders), "", ""}
	return t, nil
}

func dayOf(day string) *time.Time {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return nil
	}
	return &t
}
