package pricing

import (
	"context"
	"errors"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costing"
)

// PartnerPreview is what a Partner's hand-over will be paid when it is
// dated (partner_views._partner_cost_preview over costing_service.preview):
// the operational card's amount, the labels of its lines that cost
// anything, and whether a rate is missing.
type PartnerPreview struct {
	Amount  int64
	Labels  []string
	Missing bool
}

// PreviewPartnerWork prices the approved work as the preview does for
// partner delivery: no destination named (the drawer's input carries no
// school), nobody's night, the card in force now, each line named as the
// card names it. It answers nil for a costing profile the recipe does not
// know, where the preview's failure shows no payment.
func PreviewPartnerWork(ctx context.Context, db Querier, workflowKind, itemID, profile string) (*PartnerPreview, error) {
	in := Input{
		Activity: costing.Activity{ActivityType: workflowKind, DeliveryType: "partner",
			AccommodationKey: traveller{}.accommodationKey()},
		CatalogueItemID: itemID,
		Profile:         profile,
	}
	d, err := Price(ctx, db, in)
	if errors.Is(err, ErrUnknownProfile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &PartnerPreview{Amount: d.Operational.Amount, Labels: []string{}, Missing: d.Operational.CostMissing}
	for _, line := range d.Operational.Lines {
		if line.Amount == 0 {
			continue
		}
		out.Labels = append(out.Labels, cardLabel(d.OperationalCard, line))
	}
	return out, nil
}

// cardLabel is the line as the CD Cost Catalogue names it, the recipe's own
// label for a line the card does not carry.
func cardLabel(card *Card, line costing.Line) string {
	if card != nil {
		if s, ok := card.Settings[line.Key]; ok && strings.TrimSpace(s.Label) != "" {
			return strings.TrimSpace(s.Label)
		}
	}
	return line.Label
}
