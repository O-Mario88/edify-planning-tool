package importbatch

import (
	"slices"
	"strconv"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// spot is a district or a sub-county: Region is a district's region, or a
// sub-county's district.
type spot struct{ ID, Name, Region string }

// ground is the geography a file's place names are matched to, read once for
// the whole file (_build_geography_index).
type ground struct {
	districts, subs       []spot
	district, sub         map[string]*spot
	districtNames, subsOf map[string][]*spot
	districtAlso, subAlso map[string]string
}

// ours leaves out the places of a region recorded in another country.
func ours(region string) string {
	return `NOT EXISTS (SELECT 1 FROM region g JOIN country_registry.country_alias a ON a.alias = btrim(g.country)
  JOIN country_registry.country k ON k.id = a.country_id WHERE g.id = ` + region + ` AND k.code <> $1)`
}

func readGround(c *desk.Call) (*ground, error) {
	districts, err := desk.Rows[spot](c, `SELECT d.id, d.name, COALESCE(d.region_id, '') FROM district d WHERE `+ours("d.region_id")+` ORDER BY d.name, d.id`, homecountry.Code)
	if err != nil {
		return nil, err
	}
	subs, err := desk.Rows[spot](c, `SELECT s.id, s.name, s.district_id FROM sub_county s JOIN district d ON d.id = s.district_id WHERE `+ours("d.region_id")+` ORDER BY s.name, s.id`, homecountry.Code)
	if err != nil {
		return nil, err
	}
	type alias struct{ Level, Name, ID string }
	also, err := desk.Rows[alias](c, `SELECT admin_level, normalized_alias, admin_id FROM geography_alias WHERE admin_level IN ('district', 'sub_county') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	g := newGround(districts, subs)
	for _, a := range also {
		into := g.districtAlso
		if a.Level == "sub_county" {
			into = g.subAlso
		}
		if _, taken := into[key(a.Name)]; !taken {
			into[key(a.Name)] = a.ID
		}
	}
	return g, nil
}

func newGround(districts, subs []spot) *ground {
	g := &ground{districts: districts, subs: subs, district: map[string]*spot{}, sub: map[string]*spot{}, districtNames: map[string][]*spot{},
		subsOf: map[string][]*spot{}, districtAlso: map[string]string{}, subAlso: map[string]string{}}
	for i := range districts {
		d := &districts[i]
		g.district[d.ID] = d
		g.districtNames[key(d.Name)] = append(g.districtNames[key(d.Name)], d)
	}
	for i := range subs {
		x := &subs[i]
		g.sub[x.ID] = x
		g.subsOf[x.Region] = append(g.subsOf[x.Region], x)
	}
	return g
}

// find is _resolve_geography: the district and sub-county two names mean. A
// district left out is read from the sub-county when only one district has
// it; unsure lists the districts when several do.
func (g *ground) find(districtName, subName string) (district, sub *spot, unsure []string) {
	d, s := key(districtName), key(subName)
	if d != "" {
		if exact := g.districtNames[d]; len(exact) > 0 {
			district = exact[0]
		}
		if district == nil {
			district = g.district[g.districtAlso[d]]
		}
		if district == nil {
			for i := range g.districts {
				if strings.Contains(key(g.districts[i].Name), d) {
					district = &g.districts[i]
					break
				}
			}
		}
	}
	if s == "" {
		return district, nil, nil
	}
	if district == nil {
		matches := g.matching(func(x *spot) bool { return key(x.Name) == s })
		if len(matches) == 0 {
			if also := g.sub[g.subAlso[s]]; also != nil {
				matches = []*spot{also}
			}
		}
		if len(matches) == 0 {
			matches = g.matching(func(x *spot) bool { return strings.Contains(key(x.Name), s) })
		}
		in := []string{}
		for _, m := range matches {
			if !slices.Contains(in, m.Region) {
				in = append(in, m.Region)
			}
		}
		switch {
		case len(in) == 1:
			district = g.district[in[0]]
		case len(in) > 1:
			for _, id := range in {
				if at := g.district[id]; at != nil {
					unsure = append(unsure, at.Name)
				}
			}
			slices.Sort(unsure)
			return nil, nil, unsure
		}
	}
	if district == nil {
		return nil, nil, nil
	}
	mine := g.subsOf[district.ID]
	for _, x := range mine {
		if key(x.Name) == s {
			return district, x, nil
		}
	}
	if also := g.sub[g.subAlso[s]]; also != nil && also.Region == district.ID {
		return district, also, nil
	}
	for _, x := range mine {
		if strings.Contains(key(x.Name), s) {
			return district, x, nil
		}
	}
	return district, nil, nil
}

func (g *ground) matching(is func(*spot) bool) (out []*spot) {
	for i := range g.subs {
		if is(&g.subs[i]) {
			out = append(out, &g.subs[i])
		}
	}
	return out
}

// ── Staff names ─────────────────────────────────────────────────────────────

// holder is who a file's staff name means. Without an id the name means
// nobody, or more than one person.
type holder struct {
	id, name string
	twice    bool
	// pending: they have not taken up their account yet.
	pending bool
}

// standing is the school's account_owner_status.
func (h holder) standing() string {
	switch {
	case h.name == "":
		return "pending"
	case h.id != "":
		return "matched"
	case h.twice:
		return "ambiguous"
	}
	return "unmatched"
}

// person is normalize_name's key.
func person(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }

// resolveOwners reads each staff name once, keyed by person. A name no
// account has gets one, waiting to be invited, which holds its schools
// (_auto_create_user_from_upload).
func resolveOwners(c *desk.Call, rows []importing) (map[string]holder, error) {
	out := map[string]holder{}
	names := []string{}
	for _, r := range rows {
		k := person(r.Owner)
		if _, had := out[k]; k != "" && !had {
			out[k] = holder{name: strings.Join(strings.Fields(r.Owner), " ")}
			names = append(names, k)
		}
	}
	if len(names) == 0 {
		return out, nil
	}
	type found struct {
		Name, Staff, Status string
		Field               bool
	}
	list, err := desk.Rows[found](c, `SELECT lower(regexp_replace(btrim(u.name), '\s+', ' ', 'g')), COALESCE(sp.id, ''), u.status,
  u.roles && ARRAY['CCEO', 'Program Lead']::varchar[] AND u.status IN ('active', 'pending_invited')
 FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
 WHERE u.deleted_at IS NULL AND lower(regexp_replace(btrim(u.name), '\s+', ' ', 'g')) = ANY ($1)`, names)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, f := range list {
		taken[f.Name] = true
	}
	// Someone signed in to the team wins over a pending account of the same
	// name, as the existing matching reads them.
	for _, status := range []string{"active", "pending_invited"} {
		for _, k := range names {
			h := out[k]
			if h.id != "" || h.twice {
				continue
			}
			for _, f := range list {
				if f.Name != k || !f.Field || f.Staff == "" || f.Status != status {
					continue
				}
				if h.id != "" {
					h.id, h.twice = "", true
					break
				}
				h.id, h.pending = f.Staff, status != "active"
			}
			out[k] = h
		}
	}
	for _, k := range names {
		if taken[k] {
			continue
		}
		h := out[k]
		if h.id, err = openAccount(c, h.name); err != nil {
			return nil, err
		}
		h.pending = true
		out[k] = h
	}
	return out, nil
}

// openAccount is a CCEO's account waiting for an address and an invitation.
func openAccount(c *desk.Call, name string) (string, error) {
	part := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' {
			return r
		}
		return -1
	}, strings.ReplaceAll(strings.ToLower(name), " ", "."))
	email := "pending." + part + "@edify.org"
	for n := 1; ; n++ {
		var used bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM "user" WHERE email = $1)`, []any{email}, &used); err != nil {
			return "", err
		}
		if !used {
			break
		}
		email = "pending." + part + "." + strconv.Itoa(n) + "@edify.org"
	}
	user, staff := cuid.New(), cuid.New()
	// The password is one nothing hashes to, so no one can sign in with it.
	if _, err := c.Exec(`INSERT INTO "user" (id, email, name, password, roles, active_role, status, is_active, must_change_password, is_superuser, is_staff,
  created_at, updated_at, failed_login_count, lockout_cycle_count, lockout_escalated, mfa_enabled, mfa_channel, sms_money_alerts, last_seen_path, last_seen_action,
  environment, source)
 VALUES ($1, $2, $3, $4, ARRAY['CCEO']::varchar[], 'CCEO', 'pending_invited', false, false, false, false, $5, $5, 0, 0, false, false, 'email', true, '', '',
  'production', 'manual_upload')`, user, email, clip(name, 255), "!"+cuid.New()+cuid.New(), c.Now); err != nil {
		return "", err
	}
	if _, err := c.Exec(`INSERT INTO staff_profile (id, user_id, title, country, onboarding_state, environment, source, created_at, updated_at)
 VALUES ($1, $2, 'CCEO', '`+homecountry.SQLName+`', 'pending', 'production', 'manual_upload', $3, $3)`, staff, user, c.Now); err != nil {
		return "", err
	}
	_, err := c.Exec(`INSERT INTO staff_setup_candidate (id, created_at, updated_at, full_name, normalized_name, school_count, sample_school_ids, email, status, matched_user_id)
 VALUES ($1, $2, $2, $3, $4, 0, '{}', $5, 'pending_profile', $6) ON CONFLICT (normalized_name) DO NOTHING`,
		cuid.New(), c.Now, clip(name, 255), clip(person(name), 255), email, user)
	if err != nil {
		return "", err
	}
	return staff, c.Audit("admin.user_created", "user", user, map[string]any{"email": email, "roles": []any{"CCEO"}, "invited": false, "from": "school_upload"})
}

// keepCandidates counts the schools waiting on each staff name an Admin has
// still to set up (_bulk_upsert_staff_candidates).
func keepCandidates(c *desk.Call, holders map[string]holder, schools map[string][]string, batch string) error {
	for k, list := range schools {
		if _, err := c.Exec(`INSERT INTO staff_setup_candidate AS s (id, created_at, updated_at, full_name, normalized_name, source_upload_batch, school_count, sample_school_ids, status)
 VALUES ($1, $2, $2, $3, $4, $5, cardinality($6::varchar[]), ($6::varchar[])[1:20], 'pending_profile')
 ON CONFLICT (normalized_name) DO UPDATE SET school_count = s.school_count + EXCLUDED.school_count, updated_at = $2,
  sample_school_ids = (ARRAY(SELECT x FROM unnest(s.sample_school_ids || EXCLUDED.sample_school_ids) WITH ORDINALITY AS t (x, n) GROUP BY x ORDER BY min(n)))[1:20],
  source_upload_batch = COALESCE(NULLIF(s.source_upload_batch, ''), EXCLUDED.source_upload_batch)`,
			cuid.New(), c.Now, clip(holders[k].name, 255), clip(k, 255), batch, list); err != nil {
			return err
		}
	}
	return nil
}
