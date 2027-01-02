package hrtoday

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// Waiting is one thing HR Today shows as waiting on HR.
type Waiting struct {
	Kind, Title, Detail, Person, Due, URL, Severity string
}

// WaitingOnHR is HR Today's first queue for p, worst first: what HR itself
// must do. The other queues are other people's work.
func (s *Service) WaitingOnHR(ctx context.Context, p auth.Principal) ([]Waiting, error) {
	items, _, err := s.open(ctx, p)
	if err != nil {
		return nil, err
	}
	var out []Waiting
	for _, x := range items {
		if x.group == waitingOnHR {
			out = append(out, Waiting{Kind: x.kind, Title: x.title, Detail: x.detail, Person: x.person, Due: x.due, URL: x.url, Severity: x.severity})
		}
	}
	return out, nil
}
