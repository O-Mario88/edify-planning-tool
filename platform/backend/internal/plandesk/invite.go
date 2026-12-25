package plandesk

import (
	"context"
	"fmt"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustermembership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const (
	sessionsOnly   = "Only a cluster training or meeting invites schools."
	noChampions    = "Champion schools receive no cluster training or meeting, so they cannot be invited to this session."
	noneToInvite   = "There is no other school to invite: every operating school held by this cluster's officer is already in the cluster."
	inviteSubtitle = "The school joins this cluster and is invited to the session at once."
)

// session is open_session.
func (s *Service) session(c *desk.Call) (*plan, error) {
	a, err := s.read(c, c.Args[0])
	if err == nil && !a.Session {
		return nil, desk.Refuse(sessionsOnly)
	}
	return a, err
}

type candidate struct{ ID, Name, Code, Cluster string }

// addable is addable_schools: operating, not Champion, not already in the
// cluster, and held by the cluster's officer.
func addable(c *desk.Call, a *plan) ([]candidate, error) {
	holder := a.Holder
	if holder == "" {
		holder = c.Person.StaffProfileID
	}
	return desk.Rows[candidate](c, `SELECT s.id, s.name, s.school_id, COALESCE(k.name, '') FROM school s LEFT JOIN cluster k ON k.id = s.cluster_id
 WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') AND s.school_type <> 'champion' AND s.cluster_id IS DISTINCT FROM $1
   AND s.account_owner_id IN (SELECT $2::varchar UNION SELECT p.id FROM staff_profile p WHERE p.id = $2 OR p.user_id = $2
     UNION SELECT p.user_id FROM staff_profile p WHERE p.id = $2 OR p.user_id = $2) ORDER BY s.name, s.id`, a.Cluster, holder)
}

func (s *Service) inviteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := s.session(c)
	if err != nil {
		return nil, err
	}
	schools, err := addable(c, a)
	if err != nil {
		return nil, err
	}
	if len(schools) == 0 {
		return nil, desk.Refuse(noneToInvite)
	}
	options := []*screensv1.DrawerOption{{Label: "Choose a school"}}
	for _, x := range schools {
		where := "in no cluster"
		if x.Cluster != "" {
			where = "now in " + x.Cluster
		}
		options = append(options, &screensv1.DrawerOption{Value: x.ID, Label: fmt.Sprintf("%s · %s · %s", x.Name, x.Code, where)})
	}
	return desk.Form("Invite a school to "+a.Name, inviteSubtitle, "Add and invite", desk.Select("invite_school_id", "School", "", true, options)), nil
}

// invite is add_school_to_session.
func (s *Service) invite(c *desk.Call) (desk.Answer, error) {
	a, err := s.session(c)
	if err != nil {
		return desk.Answer{}, err
	}
	var sc struct{ ID, Name, Owner, Cluster, Status, Type string }
	found, err := c.One(`SELECT id, name, COALESCE(account_owner_id, ''), COALESCE(cluster_id, ''), COALESCE(operational_status, ''), COALESCE(school_type, '')
 FROM school WHERE id = $1 AND deleted_at IS NULL`, []any{c.Values.Text("invite_school_id")}, &sc.ID, &sc.Name, &sc.Owner, &sc.Cluster, &sc.Status, &sc.Type)
	switch {
	case err != nil:
		return desk.Answer{}, err
	case !found:
		return desk.Answer{}, desk.Refuse("That school is not in Edify.")
	case sc.Status != "active" && sc.Status != "reopened":
		return desk.Answer{}, desk.Refuse("%s is closed, so it cannot be invited.", sc.Name)
	case sc.Type == "champion":
		return desk.Answer{}, desk.Refuse(noChampions)
	}
	joined := sc.Cluster != a.Cluster
	if joined {
		school := clustermembership.School{ID: sc.ID, Name: sc.Name, AccountOwner: sc.Owner}
		j, refusal, err := s.Joins.JoinInTx(c, c.Tx(), c.Person, school, a.Cluster, "Added to the session on "+isoOf(a.Day)+".", c.Now, c.Origin)
		if err != nil {
			return desk.Answer{}, err
		}
		if refusal != "" {
			return desk.Answer{}, desk.Refuse("%s", refusal)
		}
		c.AfterCommit(func(ctx context.Context) { s.Joins.Tell(ctx, c.Person, school, a.ClusterName, j, c.Now, c.Origin) })
	}
	done := desk.Answer{Message: sc.Name + " is in this cluster and invited to this session."}
	invited, err := desk.Column[string](c, `SELECT school_id FROM cluster_activity_attendance WHERE activity_id = $1 AND invited ORDER BY id`, a.ID)
	if err != nil || slices.Contains(invited, sc.ID) {
		return done, err
	}
	reprice, err := s.Plans.SetInvited(c, c.Tx(), c.Person, a.ID, append(invited, sc.ID), c.Now)
	if err != nil {
		return desk.Answer{}, said(err)
	}
	c.AfterCommit(func(ctx context.Context) {
		s.Plans.MarkCredited(ctx, a.ID)
		if reprice {
			s.Plans.RepriceSession(ctx, a.ID)
		}
	})
	return done, c.Audit("activity.school_added", "Activity", a.ID, map[string]any{"school_id": sc.ID, "cluster_id": a.Cluster, "joined_cluster": joined})
}
