-- What the lending pages read (internal/lending): the lender's Home, the loan
-- register, a loan's own page, and Business Transformation's Home and partner
-- pages. Reads only: every write goes through gateway_loans_ledger
-- (loans_ledger_roles.sql), but for the messages and history of a loan, which
-- edify_activities_rw already adds.
--
-- Run as the owner of the tables. Safe to run again.
GRANT SELECT ON
  bt_mfi_loan, bt_mfi_organization, bt_mfi_membership, bt_loan_purpose, bt_loan_purpose_allocation,
  bt_loan_status_history, bt_loan_disbursement, bt_loan_disbursement_reversal,
  bt_loan_repayment_installment, bt_repayment_transaction, bt_repayment_allocation, bt_repayment_snapshot,
  bt_loan_verification_requirement, bt_loan_use_result, bt_purpose_asset_output, bt_enrolment_snapshot,
  bt_funding_facility, bt_funding_facility_tranche, bt_funding_facility_tranche_reversal
TO edify_gateway, edify_activities_rw;
