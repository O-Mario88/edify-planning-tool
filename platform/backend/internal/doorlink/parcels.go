package doorlink

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
)

// get reads what the door has for this copy.
func (l *Link) get(ctx context.Context, path string, into any) error {
	a, err := l.call(ctx, http.MethodGet, path, l.cfg.Key, nil, nil)
	if err != nil {
		return err
	}
	if a.status != http.StatusOK {
		return fmt.Errorf("doorlink: the front door answered %d", a.status)
	}
	return json.Unmarshal(a.body, into)
}

// Send hands over what this copy has for others. The door says what it
// could not take, and why.
func (l *Link) Send(ctx context.Context, list []parcels.Parcel) ([]parcels.Receipt, error) {
	a, err := l.call(ctx, http.MethodPut, "/internal/door/parcels", l.cfg.Key, map[string]any{"parcels": list}, nil)
	if err != nil {
		return nil, err
	}
	if a.status != http.StatusOK {
		return nil, fmt.Errorf("doorlink: the front door answered %d", a.status)
	}
	var out struct {
		Refused []parcels.Receipt `json:"refused"`
	}
	return out.Refused, json.Unmarshal(a.body, &out)
}

// Waiting is what others have for this copy.
func (l *Link) Waiting(ctx context.Context) ([]parcels.Parcel, error) {
	var out struct {
		Parcels []parcels.Parcel `json:"parcels"`
	}
	return out.Parcels, l.get(ctx, "/internal/door/parcels", &out)
}

// Taken says what became of what this copy was given.
func (l *Link) Taken(ctx context.Context, list []parcels.Receipt) error {
	return l.put(ctx, "/internal/door/parcels/taken", map[string]any{"receipts": list})
}

// Receipts is what became of what this copy sent, of one kind.
func (l *Link) Receipts(ctx context.Context, kind string) ([]parcels.Receipt, error) {
	var out struct {
		Receipts []parcels.Receipt `json:"receipts"`
	}
	return out.Receipts, l.get(ctx, "/internal/door/parcels/"+kind+"/sent", &out)
}

// Open are the countries that have Edify now, as the door lists them.
func (l *Link) Open(ctx context.Context) []country.Neighbour {
	out := []country.Neighbour{}
	for _, c := range l.Countries(ctx) {
		out = append(out, country.Neighbour{Code: c.Code, Name: c.Name, TimeZone: c.TimeZone, Currency: c.Currency})
	}
	return out
}
