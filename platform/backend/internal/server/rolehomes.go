package server

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminops"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rolehome"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// roleHomes are the dashboards of the roles that have their own page there.
func roleHomes(pool *pgxpool.Pool, hr rolehome.HumanResources, region *regional.Service, program *programlead.Service, learning *teacherlearning.Service, country rolehome.CountryMap, tasks *todos.Service, technology *edtech.Service) map[string]detailpages.RoleHome {
	region.Waiting = waitingFor(tasks)
	return map[string]detailpages.RoleHome{
		"RegionalProgramLead":             rolehome.RegionalLead{DB: pool, Now: time.Now, Menu: region.Menu, Program: program.Overview}.Page,
		"RegionalEducationTechnologyLead": technology.Home,
		"OnlineTrainingCoordinator":       learning.Home,
		"Admin":                           adminops.NewService(pool).Dashboard,
		"RegionalVicePresident":           rolehome.VicePresident{DB: pool, Now: time.Now, Measures: tasks, Region: region.Overview, Home: region.Home}.Page,
		"HumanResources":                  hr.Page,
		"ProjectCoordinator":              rolehome.Coordinator{DB: pool, Now: time.Now, Todos: tasks, Today: todaypage.NewService(pool, time.Now), Map: country}.Page,
	}
}

// waitingFor is what a regional leader's To-Do holds for their own decision,
// for their Home.
func waitingFor(tasks *todos.Service) func(context.Context, auth.Principal) ([]regional.Matter, error) {
	return func(ctx context.Context, p auth.Principal) ([]regional.Matter, error) {
		q, served, err := tasks.HomeQueue(ctx, p)
		if err != nil || !served {
			return nil, err
		}
		out := []regional.Matter{}
		for _, r := range q.Rows {
			if !r.Actionable || r.ActionURL == "" {
				continue
			}
			about := r.Description
			if about == "" {
				about = r.Linked
			}
			out = append(out, regional.Matter{ID: r.ID, Title: r.Title, About: about, Short: r.Linked, Label: r.ActionLabel, URL: r.ActionURL, Late: r.DueTone == "danger" || strings.Contains(strings.ToLower(r.DueLabel), "overdue")})
		}
		return out, nil
	}
}
