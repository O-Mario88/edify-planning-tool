// Package pagegate holds what every page Go builds (internal/clusterpage and
// the ones beside it) shares with the gateway's page service.
package pagegate

import (
	"context"
	"errors"
	"net/url"
)

// ErrNotAvailable is a page refused to the reader, which the existing feed
// answers as a page that is not there.
var ErrNotAvailable = errors.New("pagegate: the page is not available to this reader")

// OnlyKnown is the query a page is asked with. With Django absent a page
// ignores the words it does not read (a campaign tag, an old link's filter)
// as the existing application does; while Django serves, the query is
// left whole so that the page can hand on what it does not know.
func OnlyKnown(ctx context.Context, query url.Values, known func(key string) bool) url.Values {
	if !DjangoAbsent(ctx) {
		return query
	}
	out := url.Values{}
	for key, values := range query {
		if known(key) && len(values) > 0 {
			out[key] = values
		}
	}
	return out
}
