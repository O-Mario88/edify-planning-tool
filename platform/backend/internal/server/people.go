package server

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myteam"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// staffPeople is who a staff profile opens to, who is on a Programme Lead's
// team, and what the lead follows about an officer: the People Directory's
// reach and My Team's roster.
func staffPeople(pool *pgxpool.Pool) schoolprofile.People {
	return schoolprofile.People{
		Reach: func(ctx context.Context, p auth.Principal, args []any) (string, []any, error) {
			where, args, _, err := hrregister.PeopleReachUsers(ctx, pool, p, args)
			return where, args, err
		},
		Team: func(ctx context.Context, lead string) ([]string, error) {
			return myteam.TeamMemberIDs(ctx, pool, lead, time.Now())
		},
		Supervision: func(ctx context.Context, p auth.Principal, staffID, userID, name string) (*screensv1.PageBlock, []*screensv1.PageAction, error) {
			return myteam.Supervision(ctx, pool, time.Now(), p, staffID, userID, name)
		},
	}
}
