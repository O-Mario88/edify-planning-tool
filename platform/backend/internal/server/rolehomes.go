package server

import (
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminops"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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
	return map[string]detailpages.RoleHome{
		"RegionalProgramLead":             rolehome.RegionalLead{DB: pool, Now: time.Now, Menu: region.Menu, Program: program.Overview}.Page,
		"RegionalEducationTechnologyLead": technology.Home,
		"OnlineTrainingCoordinator":       learning.Home,
		"Admin":                           adminops.NewService(pool).Dashboard,
		"RegionalVicePresident":           rolehome.VicePresident{DB: pool, Now: time.Now, Measures: tasks, Region: region.Overview}.Page,
		"HumanResources":                  hr.Page,
		"ProjectCoordinator":              rolehome.Coordinator{DB: pool, Now: time.Now, Todos: tasks, Today: todaypage.NewService(pool, time.Now), Map: country}.Page,
	}
}
