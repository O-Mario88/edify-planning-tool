// Package helpcontext answers "Help for this page" (/help/context,
// apps.help_center.views.contextual): the article filed for the page's
// address, else the guide that owns its part of Edify, else Getting started,
// whichever of them the reader may read.
package helpcontext

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const Path = "/help/context"

type Service struct {
	db schooldirectory.Querier
}

func NewService(db schooldirectory.Querier) *Service {
	return &Service{db: db}
}

func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if strings.TrimRight(path, "/") != Path {
		return nil, false, nil
	}
	target := strings.TrimSpace(query.Get("for"))
	if target == "" {
		target = "/"
	}
	status := strings.TrimSpace(query.Get("status"))

	pattern, owner := helpcenter.RouteOf(target)
	var title, slug, summary, categoryName string
	err := s.db.QueryRow(ctx, `
SELECT a.title, a.slug, a.summary, c.name
FROM (
  SELECT rc.article_id, 0 AS place, rc.priority
  FROM help_center_helparticleroutecontext rc
  WHERE rc.route_pattern = $1 AND ($2 = '' OR rc.workflow_status IN ('', $2))
  UNION ALL SELECT id, 1, 0 FROM help_center_helparticle WHERE slug = $3
  UNION ALL SELECT id, 2, 0 FROM help_center_helparticle WHERE slug = 'getting-started'
) offered
JOIN help_center_helparticle a ON a.id = offered.article_id
JOIN help_center_helpcategory c ON c.id = a.category_id
WHERE a.state IN ('published', 'review_due')
  AND (
    NOT EXISTS (SELECT 1 FROM help_center_helparticleroleaccess ra WHERE ra.article_id = a.id)
    OR EXISTS (SELECT 1 FROM help_center_helparticleroleaccess ra WHERE ra.article_id = a.id AND ra.role = $4)
  )
ORDER BY offered.place, offered.priority, a.id
LIMIT 1`, pattern, status, owner, p.ActiveRole).Scan(&title, &slug, &summary, &categoryName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, true, pagegate.ErrForbidden
	}
	if err != nil {
		return nil, true, err
	}

	items := []*screensv1.PagePanelItem{}
	if summary != "" {
		items = append(items, &screensv1.PagePanelItem{
			Kind: &screensv1.PagePanelItem_Text{Text: summary},
		})
	}
	items = append(items, &screensv1.PagePanelItem{
		Kind: &screensv1.PagePanelItem_Text{Text: "Context: " + target},
	})
	return &screensv1.GetPageResponse{
		WebPath: Path,
		Header: &screensv1.PageHeader{
			Eyebrow:     categoryName,
			Title:       title,
			Description: summary,
			Actions: []*screensv1.PageAction{{
				Key: "article", Label: "Open Full Guide", Enabled: true, Primary: true, Href: "/help/articles/" + slug,
			}},
		},
		Blocks: []*screensv1.PageBlock{{
			Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{
				Title: title,
				Items: items,
			}},
		}},
	}, true, nil
}
