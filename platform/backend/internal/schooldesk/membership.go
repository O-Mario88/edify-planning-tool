package schooldesk

import (
	"context"
	"errors"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustermembership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// Joins puts one school in a cluster (clustermembership.Service).
type Joins interface {
	SchoolForm(ctx context.Context, p auth.Principal, schoolID string) (*screensv1.AddToClusterForm, error)
	SchoolSave(ctx context.Context, p auth.Principal, req *screensv1.AddToClusterRequest, origin activities.Origin) (*screensv1.SchoolActionResult, error)
}

const notJoined = "This school's cluster could not be changed. Open the school and try again."

func (s *Service) joinDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, err := s.joins.SchoolForm(c, c.Person, c.Args[0])
	switch {
	case errors.Is(err, clustermembership.ErrHandOn):
		return nil, desk.Refuse(notJoined)
	case err != nil:
		return nil, err
	case f.GetRefused() != "":
		return nil, desk.Refuse("%s", f.GetRefused())
	case f.GetError() != "":
		return nil, desk.Refuse("%s", f.GetError())
	}
	only := func(item *desk.Item, action string) *desk.Item {
		item.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "cluster_action_type", Values: []string{action}}}
		return item
	}
	list := []*screensv1.DrawerOption{{Label: "Select a cluster"}}
	for _, k := range f.GetClusters() {
		list = append(list, &screensv1.DrawerOption{Value: k.GetValue(), Label: k.GetLabel(), Disabled: k.GetDisabled(), Detail: k.GetReason()})
	}
	items := []*desk.Item{}
	for _, text := range []string{f.GetOwnerNote(), f.GetClusterNotice()} {
		if text != "" {
			items = append(items, desk.Line(text))
		}
	}
	action := "existing"
	if !f.GetHasSelectableCluster() {
		action = "new"
	}
	name := desk.Input("text", "new_cluster_name", "New cluster name", "", false)
	name.GetField().Placeholder, name.GetField().Help = f.GetNewClusterPlaceholder(), f.GetNewClusterNote()
	items = append(items, desk.Select("cluster_action_type", "Add to", action, true, desk.Choices{{"existing", "An existing cluster"}, {"new", "A new cluster"}}.Options("")),
		only(desk.Select("existing_cluster_id", "Cluster", f.GetPreselectedClusterId(), false, list), "existing"), only(name, "new"),
		desk.Area("reason", "Reason", "", f.GetIsChange(), 0, f.GetReasonPlaceholder()))
	if f.GetConfirmLabel() != "" {
		items = append(items, desk.Tick("confirm_change", f.GetConfirmLabel(), false, ""))
	}
	return desk.Form(f.GetTitle(), f.GetCurrentClusterName(), f.GetSubmitLabel(), items...), nil
}

func (s *Service) join(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	said, err := s.joins.SchoolSave(c, c.Person, &screensv1.AddToClusterRequest{SchoolId: c.Args[0], ActionType: v.Text("cluster_action_type"),
		ClusterId: v.Text("existing_cluster_id"), NewClusterName: v.Text("new_cluster_name"), Reason: v.Text("reason"), ConfirmChange: v.On("confirm_change")}, c.Origin)
	switch {
	case errors.Is(err, clustermembership.ErrHandOn):
		return desk.Answer{}, desk.Refuse(notJoined)
	case err != nil:
		return desk.Answer{}, err
	case said.GetRefused() != "":
		return desk.Answer{}, desk.Refuse("%s", said.GetRefused())
	case !said.GetSaved():
		return desk.Answer{}, desk.Refuse("%s", said.GetError())
	}
	return desk.Answer{Message: said.GetMessage()}, nil
}

func (s *Service) takeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, desk.Refuse("School not found.")
	}
	return desk.Confirm("Take this school", sc.Name, say("Take %s into your portfolio? You become its responsible staff member.", sc.Name), "Take school")(c)
}
