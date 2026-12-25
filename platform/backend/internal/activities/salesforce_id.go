package activities

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// maxRawSalesforceID is MAX_RAW_ID_LENGTH: what normalising looks at.
const maxRawSalesforceID = 256

// EntrySalesforceID is normalize_salesforce_id and is_valid_new_entry for
// an ID entered for a kind of work ("visit" or "training"): the value kept,
// or the refusal naming the forms it may take.
func EntrySalesforceID(raw, kind string) (string, error) {
	if letters := []rune(raw); len(letters) > maxRawSalesforceID {
		raw = string(letters[:maxRawSalesforceID])
	}
	kept := strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)
	kept = strings.ToUpper(kept)
	forms, refusal := salesforceVisitForms, salesforceFormsRefusal
	if kind == "training" {
		forms, refusal = salesforceTrainingForms, trainingFormsRefusal
	}
	if !slices.ContainsFunc(forms, func(form *regexp.Regexp) bool { return form.MatchString(kept) }) {
		return "", refuse("%s", refusal)
	}
	return kept, nil
}

// SalesforceIDHeldBy is the refusal naming the work that holds an ID.
func SalesforceIDHeldBy(ctx context.Context, q Querier, activityID string) (string, error) {
	return takenBy(ctx, q, activityID)
}
