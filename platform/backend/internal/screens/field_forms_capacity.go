package screens

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectmonitoring"
)

const (
	maxWithdrawalReason = 500
	minCapacitySchools  = 1
)

// capacitySetForm is project_capacity_set_view opened.
func capacitySetForm(ctx context.Context, s *Service, p auth.Principal, req fieldFormRequest) (*screensv1.PageDrawer, error) {
	// The form drawn again for another project carries it by the field's name.
	chosen := req.query.Get("project")
	if req.query.Has("project_id") {
		chosen = req.query.Get("project_id")
	}
	form, err := projectcapacity.NewService(s.db, s.now).SetCapacityForm(ctx, p, strings.TrimSpace(chosen))
	if err != nil {
		return nil, err
	}
	return capacitySetDrawer(form), nil
}

// capacitySetDrawer is capacity_drawer.html for a new allocation. Someone who
// already holds one is listed but not selectable: theirs is edited from its row.
func capacitySetDrawer(form projectcapacity.SetForm) *screensv1.PageDrawer {
	projects := make([]*screensv1.DrawerOption, 0, len(form.Projects)+1)
	projects = append(projects, &screensv1.DrawerOption{Label: "Choose a project"})
	for _, choice := range form.Projects {
		projects = append(projects, &screensv1.DrawerOption{Value: choice.Value, Label: choice.Label})
	}
	first := "Choose the project first"
	if form.Project != "" {
		first = "Choose a staff member"
	}
	staff := make([]*screensv1.DrawerOption, 0, len(form.Staff)+1)
	staff = append(staff, &screensv1.DrawerOption{Label: first})
	for _, choice := range form.Staff {
		option := &screensv1.DrawerOption{Value: choice.Value, Label: choice.Label}
		if choice.Taken {
			option.Disabled = true
			option.Label += " — already allocated, edit from the table"
		}
		staff = append(staff, option)
	}
	staffField := &screensv1.DrawerField{Name: "staff_id", Label: "Staff member", Kind: "select", Required: true,
		ReadOnly: form.Project == "", Options: staff}
	if form.Project != "" && len(form.Staff) == 0 {
		staffField.Help = "No active CCEO or Programme Lead works in this project's country."
	}
	return &screensv1.PageDrawer{
		Title:       "Set staff capacity",
		HasRequired: true,
		SubmitLabel: "Save Capacity",
		CancelLabel: "Cancel",
		CanSubmit:   true,
		Items: []*screensv1.DrawerItem{
			formField(&screensv1.DrawerField{Name: "project_id", Label: "Project", Kind: "select", Value: form.Project,
				Required: true, Options: projects, ReloadsPath: "/projects/capacity/set"}),
			formField(staffField),
			formField(&screensv1.DrawerField{Name: "max_schools", Label: "Maximum schools", Kind: "number", Required: true,
				Help: "The most schools this staff member can add to this project. Assigned and remaining are counted for you.",
				Min:  proto.Float64(minCapacitySchools), Step: proto.Float64(1)}),
		},
	}
}

// capacityWithdrawForm is project_withdraw_school_view opened. An enrolment
// this reader may not take out is not there for them.
func capacityWithdrawForm(ctx context.Context, s *Service, p auth.Principal, req fieldFormRequest) (*screensv1.PageDrawer, error) {
	form, err := projectcapacity.NewService(s.db, s.now).WithdrawSchoolForm(ctx, p, strings.TrimSpace(req.query.Get("enrolment")))
	if err != nil {
		return nil, err
	}
	if form == nil {
		return nil, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, "This was not found, or it is not yours to view.")
	}
	return withdrawSchoolDrawer(*form), nil
}

// withdrawSchoolDrawer is withdraw_school_drawer.html: the block and its
// reason, or the confirmation with a required reason.
func withdrawSchoolDrawer(form projectcapacity.WithdrawForm) *screensv1.PageDrawer {
	facts := &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
		{Label: "School", Value: form.School},
		{Label: "Project", Value: form.Project},
		{Label: "Assigned", Value: form.Assigned},
	}}}}
	if form.Block != nil {
		return &screensv1.PageDrawer{
			Title: "Withdraw school", HasRequired: true, CancelLabel: "Close",
			Items: []*screensv1.DrawerItem{facts, reviewNote(form.Block.Title+" "+form.Block.Message, "warning")},
		}
	}
	note := "This school has not entered project execution and can be withdrawn."
	if form.Holder != "" {
		note += " Its place returns to " + form.Holder + "'s allocation."
	}
	reasons := []*screensv1.DrawerOption{{Label: "Choose a reason"}}
	reasons = append(reasons, choiceOptions(projectcapacity.WithdrawalReasons())...)
	return &screensv1.PageDrawer{
		Title:       "Withdraw school",
		HasRequired: true,
		SubmitLabel: "Withdraw School",
		CancelLabel: "Cancel",
		CanSubmit:   true,
		Items: []*screensv1.DrawerItem{
			facts,
			reviewNote(note, "info"),
			formField(&screensv1.DrawerField{Name: "reason_code", Label: "Reason", Kind: "select", Required: true, Options: reasons}),
			formField(&screensv1.DrawerField{Name: "reason_other", Label: "Say why", Kind: "textarea", Required: true,
				MaxLength: proto.Int32(maxWithdrawalReason),
				ShowWhen:  []*screensv1.DrawerCondition{{Field: "reason_code", Values: []string{"other"}}}}),
		},
	}
}

// monitoringSchoolForm is project_monitoring_school_view: one school through
// the page's own lens.
func monitoringSchoolForm(ctx context.Context, s *Service, p auth.Principal, req fieldFormRequest) (*screensv1.PageDrawer, error) {
	form, err := projectmonitoring.NewService(s.db, s.now).SchoolDrawer(ctx, p, strings.TrimSpace(req.query.Get("enrolment")),
		strings.TrimSpace(req.query.Get("fy")))
	if err != nil {
		return nil, err
	}
	if form == nil {
		return nil, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, "This was not found, or it is not yours to view.")
	}
	return monitoringSchoolDrawer(*form), nil
}

// monitoringSchoolDrawer is monitoring_school_drawer.html.
func monitoringSchoolDrawer(form projectmonitoring.SchoolForm) *screensv1.PageDrawer {
	items := []*screensv1.DrawerItem{
		headingLine("Where it stands"),
		{Kind: &screensv1.DrawerItem_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
			{Label: "Status", Value: form.Status},
			{Label: "Activity date", Value: form.Date},
			{Label: "Added by", Value: form.AddedBy},
			{Label: "Coordinator", Value: form.Coordinator},
		}}}},
		headingLine("Project work at this school"),
	}
	if len(form.Work) > 0 {
		items = append(items, monitoringWork(form.Work))
	}
	if len(form.Work) == 0 {
		nothing := "Nothing planned here yet — awaiting the Project Coordinator."
		if form.Cancelled {
			nothing = "The work planned here was cancelled and has not been planned again — awaiting the Project Coordinator."
		}
		items = append(items, textLine(nothing))
	}
	if form.AddedFor != "" && len(form.Work) == 0 {
		items = append(items, textLine(form.AddedFor))
	}
	items = append(items, headingLine("Focus SSA"), textLine(form.Impact))
	for _, line := range form.Focus {
		items = append(items, textLine(line))
	}
	if len(form.Focus) == 0 {
		items = append(items, textLine("No focus intervention declared."))
	}
	if !form.Controls {
		items = append(items, textLine("Read only. The Project Coordinator plans this school's work, assigns it to partners, and alone withdraws or reassigns it."))
	}
	drawer := readOnlyDrawer(form.School, items)
	drawer.Subtitle = form.Subtitle
	return drawer
}

// monitoringWork lists the project work at the school, with the Project
// Coordinator's decisions on each piece.
func monitoringWork(lines []projectmonitoring.WorkLine) *screensv1.DrawerItem {
	table := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: "Work"}, {Label: "Who and when"}, {Label: "Status"}}}
	decides := false
	for _, line := range lines {
		act := &screensv1.PageCell{}
		for _, a := range [][2]string{{"Resolve", line.ResolveURL}, {"Withdraw / Reassign", line.WithdrawURL}} {
			if a[1] != "" {
				act.Actions = append(act.Actions, &screensv1.PageAction{Key: "button", Label: a[0], Enabled: true, Href: a[1], Drawer: true})
				decides = true
			}
		}
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: line.Title, Strong: true}, {Text: line.Detail}, {Text: line.Status}, act}})
	}
	if decides {
		table.Columns = append(table.Columns, &screensv1.PageColumn{Label: "Actions"})
	} else {
		for _, row := range table.Rows {
			row.Cells = row.Cells[:3]
		}
	}
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}}}}
}
