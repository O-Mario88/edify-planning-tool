package screens

// Partner Oversight's hand-over drawer (oversight_views.partner_oversight_
// detail_view), drawn by internal/partneroversight, and its save
// (partner_oversight_send_action_view): the drawer's first form, sent.

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
)

func (s *Service) partnerOversightDetailInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	if strings.TrimSuffix(path, "/") != partneroversight.DetailPath || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	d, refusal, err := partneroversight.NewService(s.db, s.clock).Detail(ctx, p, strings.TrimSpace(query.Get("assignment_id")),
		escalations.NewService(s.db, s.clock).AddresseeLabel)
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	case refusal != "":
		return &screensv1.GetDrawerResponse{Refusal: refusal}, true, nil
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

// WithPartnerOversightSend makes the hand-over drawer's save Go's.
func (s *Service) WithPartnerOversightSend(deps partneroversight.SendDeps) *Service {
	s.partnerSend = &deps
	return s
}

// partnerOversightSendInGo saves the hand-over drawer; served is false for
// another drawer, or a save Go hands on.
func (s *Service) partnerOversightSendInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (
	*screensv1.SaveDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(message.GetPath(), "?")
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || strings.TrimSuffix(path, "/") != partneroversight.DetailPath || !s.nativeForms() || s.partnerSend == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	answer, err := partneroversight.NewService(s.db, s.clock).Send(ctx, s.db, *s.partnerSend, p, query.Get("assignment_id"),
		message.GetValues()["note"], o)
	var refused *partneroversight.SendError
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}

// partnerWithdrawDrawerInGo draws the withdrawal drawer (partner_withdrawal_
// preview_view); its save stays the existing application's.
func (s *Service) partnerWithdrawDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	if strings.TrimSuffix(path, "/") != partneroversight.WithdrawPath || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	d, refusal, err := partneroversight.NewService(s.db, s.clock).Withdraw(ctx, p, query.Get("assignment_id"), query.Get("activity_id"))
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	case refusal != "":
		return &screensv1.GetDrawerResponse{Refusal: refusal}, true, nil
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

// partnerWithdrawSaveInGo saves the withdrawal drawer
// (partner_withdrawal_submit_view); served is false for another drawer, or a
// withdrawal Go hands on.
func (s *Service) partnerWithdrawSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest) (*screensv1.SaveDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(message.GetPath(), "?")
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || strings.TrimSuffix(path, "/") != partneroversight.WithdrawPath || !s.nativeForms() || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	v := message.GetValues()
	posted := func(name string) string {
		if value := strings.TrimSpace(v[name]); value != "" {
			return value
		}
		return query.Get(name)
	}
	// The recall of dated work is the partner cancel's service
	// (internal/activities); without it a recall is handed on.
	recaller, _ := s.partnerCancel.(partneroversight.Recaller)
	answer, err := partneroversight.NewService(s.db, s.clock).WithdrawSave(ctx, s.db, notificationcenter.NewWriter(s.db, s.clock),
		s.logger, recaller, p, partneroversight.WithdrawForm{
			AssignmentID: posted("assignment_id"), ActivityID: posted("activity_id"),
			ReasonCategory: v["reason_category"], Explanation: v["partner_facing_reason"], InternalNote: v["internal_note"],
			Disposition: v["disposition"], ReplacementPartnerID: v["replacement_partner_id"],
		})
	var refused *partneroversight.SendError
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}

// partnerWithdrawReviewInGo saves a withdrawal request's review form on
// Partner Oversight (partner_withdrawal_review_view); served is false for
// another form.
func (s *Service) partnerWithdrawReviewInGo(ctx context.Context, message *screensv1.SaveDrawerRequest) (*screensv1.SaveDrawerResponse, bool, error) {
	path, _, _ := strings.Cut(message.GetPath(), "?")
	id, isReview := strings.CutPrefix(message.GetForm(), partneroversight.ReviewFormPrefix)
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || !isReview || strings.TrimSuffix(path, "/") != strings.TrimSuffix(partneroversight.Path, "/") {
		return nil, false, nil
	}
	if !s.nativeForms() {
		// The existing application has no such form to hand it on to; its
		// own page decides the request.
		return &screensv1.SaveDrawerResponse{Error: partneroversight.ReviewNotHere}, true, nil
	}
	v := message.GetValues()
	recaller, _ := s.partnerCancel.(partneroversight.Recaller)
	answer, err := partneroversight.NewService(s.db, s.clock).ReviewSave(ctx, s.db, notificationcenter.NewWriter(s.db, s.clock),
		s.logger, recaller, p, partneroversight.ReviewForm{WithdrawalID: id, Decision: v["decision"], Note: v["note"],
			ReplacementPartnerID: v["replacement_partner_id"]})
	var refused *partneroversight.SendError
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}

// partnerBulkDrawerInGo draws the bulk withdrawal drawer
// (partner_bulk_withdrawal_view's GET).
func (s *Service) partnerBulkDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	if strings.TrimSuffix(path, "/") != partneroversight.BulkPath || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	d, err := partneroversight.NewService(s.db, s.clock).BulkDrawer(ctx, p, query.Get("assignment_ids"))
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

// partnerBulkSaveInGo saves it (partner_bulk_withdrawal_view's POST) with
// Django absent; a school Go would hand on hands the whole save on.
func (s *Service) partnerBulkSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest) (*screensv1.SaveDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(message.GetPath(), "?")
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || strings.TrimSuffix(path, "/") != partneroversight.BulkPath || !s.nativeForms() || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	v := message.GetValues()
	recaller, _ := s.partnerCancel.(partneroversight.Recaller)
	answer, moved, err := partneroversight.NewService(s.db, s.clock).BulkSave(ctx, s.db, notificationcenter.NewWriter(s.db, s.clock),
		s.logger, recaller, p, query.Get("assignment_ids"), partneroversight.WithdrawForm{
			ReasonCategory: v["reason_category"], Explanation: v["partner_facing_reason"], InternalNote: v["internal_note"],
			Disposition: v["disposition"], ReplacementPartnerID: v["replacement_partner_id"],
		})
	var refused *partneroversight.SendError
	switch {
	case errors.Is(err, partneroversight.ErrDetailHandOn):
		return nil, false, nil
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	case !moved:
		return &screensv1.SaveDrawerResponse{Error: answer}, true, nil
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}
