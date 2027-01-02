package activities

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// sentAlready is what the person is told when the same completion arrives
// again: a second press, or a phone whose first answer was lost.
const sentAlready = "This was saved already."

// completionIn is where work stands once its completion is in and not sent back.
var completionIn = []string{handedInStatus, "awaiting_ia_verification", "ia_verified", "accountant_confirmed", "completed", "closed"}

// repeats is whether a refused completion is one the reader already made:
// their own work, handed in, under the Salesforce ID this form gives.
func (s *Service) repeats(ctx context.Context, p auth.Principal, id string, form url.Values, err error) (bool, error) {
	var refusal *Refusal
	if !errors.As(err, &refusal) && !errors.Is(err, ErrHandOn) {
		return false, nil
	}
	ids := []string{}
	for _, field := range []string{"salesforce_id", "visit_salesforce_id"} {
		if entered, ok := normalizeSalesforceID(form.Get(field)); ok && entered != "" {
			ids = append(ids, entered)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	var made bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE id = $1 AND deleted_at IS NULL AND status = ANY($2)
  AND salesforce_activity_id = ANY($3) AND responsible_staff_id = ANY($4))`, strings.TrimSpace(id), completionIn, ids, []string{p.UserID, p.StaffProfileID}).Scan(&made); err != nil {
		return false, fmt.Errorf("activities: reading whether the completion was made already: %w", err)
	}
	return made, nil
}
