package loanrecords

import (
	"context"
	"log/slog"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pyhash"
)

// TellDisbursed is _notify_disbursement for a loan the lender recorded as
// paid out on its application: the officers and directors who follow loans
// are told. It never undoes the record, so a failure is only logged.
func (d Desk) TellDisbursed(ctx context.Context, application, school, lender string) {
	err := d.run(ctx, auth.Principal{}, activities.Origin{}, func(s *save) error {
		// An application's id is longer than a notice's subject holds.
		return s.tell(ctx, pyhash.Blake2sHex([]byte(application), 12), "", []string{roleBTO, roleCD}, activities.Notice{
			Event: "bt.loan.disbursed", Priority: "high", Title: "MFI disbursement confirmed",
			Body: lender + " confirmed a loan for " + school + "; loan-use verification is now required."})
	})
	if err != nil {
		d.Logger.ErrorContext(ctx, "loanrecords: nobody was told of a disbursement", slog.String("application", application), slog.Any("err", err))
	}
}
