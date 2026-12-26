-- What the upload pages (schools, SSA scores, bulk completion) and four
-- pages about people (one user's page, notification delivery, a performance
-- conversation's document, a pulse survey's answer page) read and save.
-- Applied by apply-roles.sh to a development, test or staging database,
-- after record_pages_roles.sql; never to production without the owner's
-- approval at cutover.
--
-- Column grants only. No table, column, index, constraint or row of the
-- existing schema is touched, and nothing here may delete a row except a
-- user's own district assignments.

-- ── Reading ────────────────────────────────────────────────────────────────

-- A Core School's plan: the days its slots are planned for.
GRANT SELECT (scheduled_for) ON core_activity_slot TO edify_gateway_ro;
-- A pulse survey's answer page: whether this person has answered. The key is
-- a keyed hash, so it names nobody.
GRANT SELECT (respondent_key) ON hr_pulse_response TO edify_gateway_ro;
-- Notification delivery: how sending stands, by channel and device. An
-- outbox event's payload stays unread.
GRANT SELECT (failure_count, revoked_reason, last_success_at) ON notification_push_subscription TO edify_gateway_ro;
GRANT SELECT (created_at, updated_at) ON notification_delivery TO edify_gateway_ro;
GRANT SELECT (event_type, status) ON outbox_event TO edify_gateway_ro;
-- A performance conversation's document: its development plan, in order.
GRANT SELECT (id, created_at) ON hr_development_plan_item TO edify_gateway_ro;
-- The upload pages: a file's rows as they were staged, and what they are
-- matched to.
GRANT SELECT (id, row_number, school_id, name, school_type, district_name, sub_county_name, enrollment, phone, contact_person, address,
  account_owner_name, status, validation_errors, raw_data, batch_id) ON school_import_row TO edify_gateway_ro;
GRANT SELECT (row_number, school_id, date_of_ssa, scores, validation_errors) ON ssa_import_row TO edify_gateway_ro;
GRANT SELECT (id, admin_level, admin_id, normalized_alias) ON geography_alias TO edify_gateway_ro;
GRANT SELECT (id, full_name, normalized_name, source_upload_batch, school_count, sample_school_ids, status, matched_user_id) ON staff_setup_candidate TO edify_gateway_ro;
GRANT SELECT (id, created_at, updated_at, kind, file_name, file_sha256, uploaded_by, status, total_rows, applied_by, applied_at, outcome_counts)
  ON bulk_completion_batch TO edify_gateway_ro;
GRANT SELECT (id, batch_id, row_number, status, message, activity_id, school_code, salesforce_id, completed_on, teachers_attended,
  leaders_attended, participating_school_codes, raw, missing_ids) ON bulk_completion_row TO edify_gateway_ro;
-- Which activity holds a Salesforce ID a file gives.
GRANT SELECT (normalized_value, activity_id) ON activity_salesforce_reference TO edify_gateway_ro;

-- ── Saving ─────────────────────────────────────────────────────────────────

-- One user's page: their home district and the districts they cover.
GRANT UPDATE (primary_district_id) ON staff_profile TO edify_identity_rw;
GRANT SELECT (id, staff_id, district_id, region_id), DELETE ON staff_geography_assignment TO edify_identity_rw;
-- Names a school file gives that match nobody yet.
GRANT INSERT (id, created_at, updated_at, full_name, normalized_name, source_upload_batch, school_count, sample_school_ids, suggested_role,
  email, phone, status, matched_user_id) ON staff_setup_candidate TO edify_identity_rw;
GRANT UPDATE (full_name, source_upload_batch, school_count, sample_school_ids, status, matched_user_id, updated_at) ON staff_setup_candidate TO edify_identity_rw;

-- A pulse survey's answer: added once, never changed.
GRANT INSERT (id, created_at, updated_at, survey_id, respondent_key, country, scores, comment) ON hr_pulse_response TO edify_activities_rw;

-- An upload: the file and its rows, then what became of them.
GRANT INSERT (id, created_at, updated_at, file_name, uploaded_by, status, total_rows), UPDATE (status, updated_at)
  ON school_import_batch, ssa_import_batch TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, batch_id, row_number, school_id, name, school_type, district_name, sub_county_name, enrollment, phone,
  contact_person, director_name, headteacher_name, address, account_owner_name, status, validation_errors, raw_data), UPDATE (status, validation_errors, updated_at)
  ON school_import_row TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, batch_id, row_number, school_id, date_of_ssa, scores, status, validation_errors),
  UPDATE (status, validation_errors, updated_at) ON ssa_import_row TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, source, file_name, original_file_name, uploaded_by, upload_type, status, row_count, total_rows,
  accepted_count, flagged_count, created_rows, updated_rows, duplicate_rows, skipped_rows, failed_rows, error_summary),
  UPDATE (status, error_summary, accepted_count, flagged_count, created_rows, updated_rows, duplicate_rows, skipped_rows, failed_rows, updated_at)
  ON upload_batch TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, upload_batch_id, row_number, school_id, status, error_message, raw_data_json)
  ON upload_batch_row_result TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, school_id, field_name, old_value, new_value, changed_by, changed_at) ON school_change_log TO edify_activities_rw;
-- Scores for a school the directory does not hold wait in the queue.
GRANT INSERT (id, created_at, updated_at, school_id, school_name_raw, district_raw, date_of_ssa, scores, reason, status, batch_id,
  match_confidence, suggested_school_id) ON unmatched_ssa_record TO edify_activities_rw;
-- A bulk completion: the file, its lines, and each line's outcome.
GRANT INSERT (id, created_at, updated_at, kind, file_name, file_sha256, uploaded_by, uploaded_by_role, status, total_rows, applied_by, outcome_counts),
  UPDATE (status, applied_by, applied_at, outcome_counts, updated_at) ON bulk_completion_batch TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, batch_id, row_number, status, message, activity_id, school_code, salesforce_id, completed_on,
  teachers_attended, leaders_attended, participating_school_codes, missing_ids, raw), UPDATE (status, message, updated_at)
  ON bulk_completion_row TO edify_activities_rw;
