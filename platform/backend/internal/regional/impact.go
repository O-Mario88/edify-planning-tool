package regional

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// Impact: what changed in the schools, over the same schools both years. It
// says how many schools a figure stands on, and what went together; it never
// says what caused it.

// areaNames are the SSA areas in the words of the impact questions.
var areaNames = desk.Choices{{"exposure_to_word_of_god", "Christ-centered education: exposure to the Word of God"}, {"christlike_behaviour", "Christ-centered education: Christlike behavior"}, {"teaching_environment", "Teaching"},
	{"leadership", "Leadership"}, {"learning_environment", "Learning environment"}, {"financial_health", "Financial health"}, {"government_requirement", "Government requirements"}, {"enrolment", "Enrollment"}}

func areaName(key string) string {
	if areaNames.Has(key) {
		return areaNames.Label(key)
	}
	return desk.Upper1(strings.ReplaceAll(key, "_", " "))
}

// both is the schools with a confirmed SSA of the same areas in the year and
// the year before. $2 is the year and $3 the one before.
const both = `scored AS MATERIALIZED (SELECT DISTINCT ON (r.school_id, r.fy) r.id, r.school_id, r.fy, r.average_score, p.country, p.school_type FROM ssa_record r JOIN placed p ON p.id = r.school_id AND NOT p.closed
   WHERE r.fy = ANY(ARRAY[$2::text, $3::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.id),
 parts AS MATERIALIZED (SELECT r.*, (SELECT array_agg(x.intervention::text ORDER BY x.intervention) FROM ssa_score x WHERE x.ssa_record_id = r.id AND x.score IS NOT NULL) AS asked FROM scored r),
 pair AS MATERIALIZED (SELECT n.school_id, n.country, n.school_type, n.id AS now_id, b.id AS before_id, n.average_score AS now, b.average_score AS before FROM parts n JOIN parts b ON b.school_id = n.school_id AND b.fy = $3 AND b.asked = n.asked WHERE n.fy = $2)`

func yearBefore(fy string) string {
	n, _ := strconv.Atoi(fy)
	return strconv.Itoa(n - 1)
}

// AreaChange is one SSA area over the schools compared.
type AreaChange struct {
	Area                   string
	Before, Now            float64
	Schools, Better, Worse int
}

func (s *Service) areaChanges(ctx context.Context, countries []string, fy string) ([]AreaChange, error) {
	return cached(ctx, s, "areas/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]AreaChange, error) {
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+both+`
 SELECT n.intervention, avg(b.score)::float8, avg(n.score)::float8, count(*), count(*) FILTER (WHERE n.score > b.score), count(*) FILTER (WHERE n.score < b.score) FROM pair p JOIN ssa_score n ON n.ssa_record_id = p.now_id AND n.score IS NOT NULL
 JOIN ssa_score b ON b.ssa_record_id = p.before_id AND b.intervention = n.intervention AND b.score IS NOT NULL GROUP BY 1 ORDER BY avg(n.score) - avg(b.score) DESC, 1`, countries, fy, yearBefore(fy))
		if err != nil {
			return nil, fmt.Errorf("regional: reading the change by area: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[AreaChange])
	})
}

// Group is some of the schools compared and how they moved.
type Group struct {
	Name            string
	Schools, Better int
	Before, Change  *float64
}

// groups compares schools by what support they had. Schools are not chosen
// for support at random, so it is what went together.
func (s *Service) groups(ctx context.Context, countries []string, fy string) ([]Group, error) {
	return cached(ctx, s, "groups/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Group, error) {
		out := []Group{{Name: "Visited and trained"}, {Name: "Visited only"}, {Name: "Trained only"}, {Name: "No visit or training on record"}, {Name: "Core schools"}, {Name: "Other schools"}}
		// The support is that of the two years the scores lie in.
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+both+`,
 done AS MATERIALIZED (SELECT a.id, a.school_id, a.activity_type = ANY($5::text[]) AS trains, a.activity_type = ANY($6::text[]) AS visits FROM activity a WHERE a.fy = ANY(ARRAY[$2::text, $3::text]) AND a.deleted_at IS NULL AND a.status = ANY($4::text[]) AND a.activity_type = ANY($5::text[] || $6::text[])),
 had AS (SELECT school_id, bool_or(visits) AS visited, bool_or(trains) AS trained FROM (SELECT school_id, visits, trains FROM done WHERE school_id IS NOT NULL UNION ALL SELECT t.school_id, false, true FROM done d JOIN cluster_activity_attendance t ON t.activity_id = d.id AND t.attended WHERE d.trains) x GROUP BY 1),
 marked AS (SELECT p.*, COALESCE(h.visited, false) AS visited, COALESCE(h.trained, false) AS trained FROM pair p LEFT JOIN had h ON h.school_id = p.school_id)
 SELECT k.n, count(m.school_id), count(*) FILTER (WHERE m.now > m.before), avg(m.before)::float8, avg(m.now - m.before)::float8
 FROM (VALUES (0), (1), (2), (3), (4), (5)) k(n) JOIN marked m ON CASE k.n WHEN 0 THEN visited AND trained WHEN 1 THEN visited AND NOT trained WHEN 2 THEN trained AND NOT visited WHEN 3 THEN NOT visited AND NOT trained WHEN 4 THEN school_type = 'core' ELSE school_type IS DISTINCT FROM 'core' END GROUP BY 1`,
			countries, fy, yearBefore(fy), rules.Delivered, rules.Training, rules.Visits)
		if err != nil {
			return nil, fmt.Errorf("regional: comparing schools by their support: %w", err)
		}
		var n int
		var g Group
		_, err = pgx.ForEachRow(rows, []any{&n, &g.Schools, &g.Better, &g.Before, &g.Change}, func() error {
			g.Name = out[n].Name
			out[n] = g
			return nil
		})
		return out, err
	})
}

// Learning is one subject's verified results in a year.
type Learning struct {
	FY, Subject                   string
	Schools, Learners, Proficient int
	Share                         *float64
}

func (s *Service) learningResults(ctx context.Context, countries []string, fy string) ([]Learning, error) {
	return cached(ctx, s, "results/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Learning, error) {
		rows, err := s.db.Query(ctx, `WITH `+placed+` SELECT r.fy, COALESCE(NULLIF(r.subject, ''), 'All subjects'), count(DISTINCT r.school_id), COALESCE(sum(r.learners_tested), 0)::int, COALESCE(sum(r.learners_proficient), 0)::int, avg(r.mean_score / NULLIF(r.max_score, 0) * 100)::float8
 FROM impact_learning_result r JOIN placed p ON p.id = r.school_id WHERE r.fy = ANY(ARRAY[$2::text, $3::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' GROUP BY 1, 2 ORDER BY 2, 1 DESC`, countries, fy, yearBefore(fy))
		if err != nil {
			return nil, fmt.Errorf("regional: reading the learning results: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[Learning])
	})
}

// Enrolled is the pupils of the schools whose enrollment is known in both
// years.
type Enrolled struct{ Schools, Before, Now int }

func (s *Service) enrolled(ctx context.Context, countries []string, fy string) (Enrolled, error) {
	return cached(ctx, s, "enrolled/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (Enrolled, error) {
		var e Enrolled
		err := s.db.QueryRow(ctx, `WITH `+placed+`, told AS (SELECT DISTINCT ON (h.school_id, h.fy) h.school_id, h.fy, h.enrollment FROM school_enrollment_history h JOIN placed p ON p.id = h.school_id AND NOT p.closed WHERE h.fy = ANY(ARRAY[$2::text, $3::text]) ORDER BY h.school_id, h.fy, h.recorded_at DESC)
 SELECT count(*)::int, COALESCE(sum(b.enrollment), 0)::int, COALESCE(sum(n.enrollment), 0)::int FROM told n JOIN told b ON b.school_id = n.school_id AND b.fy = $3 WHERE n.fy = $2`, countries, fy, yearBefore(fy)).Scan(&e.Schools, &e.Before, &e.Now)
		if err != nil {
			return e, fmt.Errorf("regional: reading the enrollment: %w", err)
		}
		return e, nil
	})
}

// Story is one accepted story of change.
type Story struct {
	Title, School, Country, Words string
	On                            *time.Time
}

func (s *Service) stories(ctx context.Context, countries []string, fy string, most int) ([]Story, int, error) {
	type told struct {
		List  []Story
		Total int
	}
	first, last := yearDays(fy)
	out, err := cached(ctx, s, fmt.Sprintf("stories/%s/%d/%s", fy, most, strings.Join(countries, ",")), func(ctx context.Context) (told, error) {
		var t told
		rows, err := s.db.Query(ctx, `SELECT m.title, COALESCE(s.name, ''), c.name, left(m.narrative, 400), m.story_date::timestamptz, count(*) OVER () FROM mscs_story m LEFT JOIN school s ON s.id = m.school_id JOIN country_registry.country_alias al ON al.alias = m.country JOIN country_registry.country c ON c.id = al.country_id
 WHERE al.country_id::text = ANY($1) AND m.status = 'approved' AND m.story_date::date BETWEEN $2::date AND $3::date ORDER BY m.story_date DESC, m.id LIMIT $4`, countries, first, last, most)
		if err != nil {
			return t, fmt.Errorf("regional: reading the stories: %w", err)
		}
		var x Story
		_, err = pgx.ForEachRow(rows, []any{&x.Title, &x.School, &x.Country, &x.Words, &x.On, &t.Total}, func() error { t.List = append(t.List, x); return nil })
		return t, err
	})
	return out.List, out.Total, err
}

func changed(v *float64) *screensv1.PageCell {
	out := cell(signed(v))
	if v != nil {
		out.Tone = map[bool]string{true: "success", false: "danger"}[*v >= 0]
	}
	return out
}

// tooFew is under how many schools a group says nothing.
const tooFew = 10

// impactBlocks are the page's tables for the view's countries; one country's
// own profile shows the same.
func (v *view) impactBlocks() ([]*screensv1.PageBlock, error) {
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	programme, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	areas, err := v.s.areaChanges(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	groups, err := v.s.groups(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	results, err := v.s.learningResults(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	pupils, err := v.s.enrolled(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	stories, told, err := v.s.stories(v.ctx, v.ids(), v.fy, 5)
	if err != nil {
		return nil, err
	}
	t, p := together(pulses, v.countries), total(programme, v.countries)
	grown, grew := none, "No school has its enrollment in both years"
	if pupils.Schools > 0 && pupils.Before > 0 {
		grown = fmt.Sprintf("%+.1f%%", (float64(pupils.Now)/float64(pupils.Before)-1)*100)
		grew = fmt.Sprintf("%s to %s pupils in %s", count(pupils.Before), count(pupils.Now), plural(pupils.Schools, "school", "schools"))
	}
	blocks := []*screensv1.PageBlock{strip("", metric("SSA change", signed(t.change()), "From "+decimal2(t.Before)+" to "+decimal2(t.Now), ""), metric("Schools compared", of(t.Compared, t.Schools), percent(share(t.Compared, t.Schools))+" of the open schools", ""),
		metric("Schools improving", percent(share(t.Improved, t.Compared)), of(t.Improved, t.Compared)+", "+count(t.Declined)+" fell", ""), metric("Core schools improving", percent(share(t.CoreImproved, t.CoreCompared)), of(t.CoreImproved, t.CoreCompared), ""),
		metric("Champion schools", count(p.Champion), "Of "+count(p.Core+p.Champion)+" core and champion schools", ""), metric("Enrollment", grown, grew, ""))}
	if v.country == "" && len(v.countries) > 1 {
		rows := []*screensv1.PageRow{}
		for _, c := range v.countries {
			if v.s.elsewhere(c) {
				rows = append(rows, blank(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code), "tab", "impact")), 6))
				continue
			}
			w := pulses[c.ID]
			rows = append(rows, row(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code), "tab", "impact")), cell(of(w.Compared, w.Schools)), cell(decimal2(w.Before)), cell(decimal2(w.Now)), changed(w.change()), cell(percent(share(w.Improved, w.Compared))), cell(percent(share(w.CoreImproved, w.CoreCompared)))))
		}
		blocks = append(blocks, table("Countries beside each other", "", []*screensv1.PageColumn{col("Country"), num("Schools compared"), num("Year before"), num("This year"), num("Change"), num("Schools improving"), num("Core improving")}, rows))
	}
	rows := []*screensv1.PageRow{}
	for _, a := range areas {
		rows = append(rows, row(cell(areaName(a.Area)), cell(decimal2(&a.Before)), cell(decimal2(&a.Now)), changed(ptr(a.Now-a.Before)), cell(count(a.Schools)), cell(count(a.Better)), cell(count(a.Worse))))
	}
	b := table("What changed, by area", "No school has two confirmed SSAs to compare.", []*screensv1.PageColumn{col("Area"), num("FY" + yearBefore(v.fy)), num("FY" + v.fy), num("Change"), num("Schools"), num("Better"), num("Worse")}, rows)
	b.GetTable().Footnote = "The same schools both years, assessed in the same areas, out of ten."
	blocks = append(blocks, b)
	rows = []*screensv1.PageRow{}
	for _, g := range groups {
		if g.Schools < tooFew {
			rows = append(rows, row(cell(g.Name), cell(count(g.Schools)), cell(none), cell("Too few to compare"), cell(none)))
			continue
		}
		rows = append(rows, row(cell(g.Name), cell(count(g.Schools)), cell(decimal2(g.Before)), changed(g.Change), cell(percent(share(g.Better, g.Schools)))))
	}
	b = table("Support and change side by side", "", []*screensv1.PageColumn{col("Schools"), num("How many"), num("Score before"), num("SSA change"), num("Improving")}, rows)
	b.GetTable().Footnote = fmt.Sprintf("On %s of %s open schools, with support in FY%s and FY%s. It shows what went together, not what caused it: schools are chosen for support, and those that began low have more room to rise. Groups under %d schools are not compared.", count(t.Compared), count(t.Schools), yearBefore(v.fy), v.fy, tooFew)
	blocks = append(blocks, b)
	rows = []*screensv1.PageRow{}
	for _, r := range results {
		rows = append(rows, row(cell(r.Subject), cell("FY"+r.FY), cell(count(r.Schools)), cell(count(r.Learners)), cell(percent(r.Share)), cell(percent(share(r.Proficient, r.Learners)))))
	}
	blocks = append(blocks, table("Learning results", "No verified test or exam result in these two years.", []*screensv1.PageColumn{col("Subject"), col("Year"), num("Schools"), num("Learners tested"), num("Average mark"), num("Proficient")}, rows),
		strip("People reached", metric("Teachers trained", big(p.Teachers+p.OnlineTeachers), "Attendances, online sessions included", ""), metric("Leaders trained", big(p.Leaders+p.OnlineLeaders), "Attendances", ""), metric("Students in schools served", big(p.Students), "Enrollment of visited or trained schools", "")))
	list := &screensv1.PageList{Title: "Stories of change", Empty: "No accepted story this year."}
	for _, x := range stories {
		where := x.Country
		if x.School != "" {
			where = x.School + ", " + where
		}
		list.Items = append(list.Items, &screensv1.PageListItem{Title: x.Title, Lines: []string{where + ", " + when(x.On), x.Words}})
	}
	if told > len(stories) {
		list.Title = fmt.Sprintf("Stories of change (%d newest of %d)", len(stories), told)
	}
	return append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}), nil
}

func (v *view) impact([]string) (*screensv1.GetPageResponse, error) {
	blocks, err := v.impactBlocks()
	if err != nil {
		return nil, err
	}
	h := v.header("Impact", "Whether schools improve, in what, and how sure that is.")
	return v.answer(h, append([]*screensv1.PageBlock{v.filters(true)}, blocks...)...), nil
}
