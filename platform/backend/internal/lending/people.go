package lending

import (
	"context"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// Who works for a lender. An administrator makes the account; Business
// Transformation, which knows the lender, joins it. Until then the person
// signs in and sees no loan.

var lenderPosts = map[string]string{roleLender: "Administrator", roleOfficer: "Loan officer"}

type worker struct{ ID, Name, Email, Role, Officer string }

func (s *Service) workers(ctx context.Context, lender string) ([]worker, error) {
	rows, err := s.pool.Query(ctx, `SELECT u.id, COALESCE(u.name, ''), u.email, CASE b.role WHEN 'admin' THEN 'MfiPartnerAdmin' ELSE 'MfiLoanOfficer' END, b.officer_reference
FROM bt_mfi_membership b JOIN "user" u ON u.id = b.user_id WHERE b.mfi_id = $1 AND b.active AND u.is_active AND u.deleted_at IS NULL ORDER BY b.role, u.name, u.id`, lender)
	return gather[worker](rows, err, "who works for the lender")
}

// team is the lender's people, with a way to add and remove one.
func (s *Service) team(ctx context.Context, lender string) (*screensv1.PageBlock, error) {
	list, err := s.workers(ctx, lender)
	if err != nil {
		return nil, err
	}
	at := PartnersPath + "/" + lender + "/people/"
	t := table("People who sign in for this lender", "Nobody can sign in for this lender yet.", nil, "Name", "Email", "Work", "")
	for _, x := range list {
		work := lenderPosts[x.Role]
		if x.Officer != "" {
			work += ", " + x.Officer
		}
		t.Rows = append(t.Rows, row(text(x.Name), text(x.Email), text(work), acts(button("", "Remove", at+x.ID+"/remove", false))))
	}
	return pagedraw.Block(t), nil
}

// lenderOf is the lender in a form's address.
func (s *Service) lenderOf(c *desk.Call) (lenderSums, error) {
	list, err := s.lenders(c, []string{c.Args[0]})
	if err != nil {
		return lenderSums{}, err
	}
	if len(list) == 0 {
		return lenderSums{}, desk.Refuse("This lender was not found.")
	}
	return list[0], nil
}

// free are the lenders' accounts that work for nobody yet.
func (s *Service) free(c *desk.Call) ([]worker, error) {
	return desk.Rows[worker](c, `SELECT u.id, COALESCE(u.name, ''), u.email, u.active_role, '' FROM "user" u WHERE u.active_role = ANY($1) AND u.is_active AND u.deleted_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM bt_mfi_membership b WHERE b.user_id = u.id AND b.active) ORDER BY u.name, u.id LIMIT 200`, []string{roleLender, roleOfficer})
}

func (s *Service) joinDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := s.lenderOf(c)
	if err != nil {
		return nil, err
	}
	list, err := s.free(c)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return desk.Informs("Add person", x.Name, desk.Line("Every lender's account is joined already. Ask an administrator to make an account for this person first, with the role MFI Partner Administrator or MFI Loan Officer.")), nil
	}
	who := desk.Choices{}
	for _, w := range list {
		who = append(who, [2]string{w.ID, w.Name + ", " + lenderPosts[w.Role] + " (" + w.Email + ")"})
	}
	return desk.Form("Add person", "They see "+x.Name+"'s loans, and no other lender's", "Add", desk.Select("person", "Person", "", true, who.Options("Choose")),
		hint(desk.Input("text", "officer", "Their number at the lender", "", false), "For a loan officer: the one the lender writes on a loan")), nil
}

func (s *Service) join(c *desk.Call) (desk.Answer, error) {
	x, err := s.lenderOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	list, err := s.free(c)
	if err != nil {
		return desk.Answer{}, err
	}
	i := slices.IndexFunc(list, func(w worker) bool { return w.ID == c.Values.Text("person") })
	officer := c.Values.Text("officer")
	switch {
	case i < 0:
		return desk.Answer{}, desk.Refuse("Choose the person. An account that already works for a lender is not in the list.")
	case len([]rune(officer)) > 64:
		return desk.Answer{}, desk.Refuse("Keep the number under 64 letters.")
	}
	role := map[string]string{roleLender: "admin", roleOfficer: "loan_officer"}[list[i].Role]
	if _, err := c.Exec(`INSERT INTO bt_mfi_membership (id, created_at, updated_at, mfi_id, user_id, role, officer_reference, active) VALUES ($1, $2, $2, $3, $4, $5, $6, TRUE)
ON CONFLICT (mfi_id, user_id) DO UPDATE SET active = TRUE, role = EXCLUDED.role, officer_reference = EXCLUDED.officer_reference, updated_at = EXCLUDED.updated_at`, cuid.New(), c.Now, x.ID, list[i].ID, role, officer); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: list[i].Name + " can now sign in for " + x.Name + "."}, c.Audit("bt.mfi.person_added", "MfiMembership", x.ID, map[string]any{"userId": list[i].ID, "role": role})
}

func (s *Service) leaveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, w, err := s.leaver(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Remove "+w.Name, x.Name, "Remove", desk.Line("They no longer see this lender's loans. What they recorded stays.")), nil
}

func (s *Service) leaver(c *desk.Call) (lenderSums, worker, error) {
	x, err := s.lenderOf(c)
	if err != nil {
		return x, worker{}, err
	}
	list, err := s.workers(c, x.ID)
	if err != nil {
		return x, worker{}, err
	}
	i := slices.IndexFunc(list, func(w worker) bool { return w.ID == c.Args[1] })
	if i < 0 {
		return x, worker{}, desk.Refuse("This person does not work for %s.", x.Name)
	}
	return x, list[i], nil
}

func (s *Service) leave(c *desk.Call) (desk.Answer, error) {
	x, w, err := s.leaver(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE bt_mfi_membership SET active = FALSE, updated_at = $3 WHERE mfi_id = $1 AND user_id = $2`, x.ID, w.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: w.Name + " no longer sees " + x.Name + "'s loans."}, c.Audit("bt.mfi.person_removed", "MfiMembership", x.ID, map[string]any{"userId": w.ID})
}
