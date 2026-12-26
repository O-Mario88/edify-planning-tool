-- Everything uploads.sql put there and what the uploads then wrote.
DELETE FROM bulk_completion_row WHERE batch_id IN (SELECT id FROM bulk_completion_batch WHERE file_name LIKE 'up-%');
DELETE FROM bulk_completion_batch WHERE file_name LIKE 'up-%';
DELETE FROM upload_batch_row_result WHERE upload_batch_id IN (SELECT id FROM upload_batch WHERE file_name LIKE 'up-%');
DELETE FROM upload_batch WHERE file_name LIKE 'up-%';
DELETE FROM unmatched_ssa_record WHERE batch_id IN (SELECT id FROM ssa_import_batch WHERE file_name LIKE 'up-%');
DELETE FROM ssa_import_row WHERE batch_id IN (SELECT id FROM ssa_import_batch WHERE file_name LIKE 'up-%');
DELETE FROM ssa_import_batch WHERE file_name LIKE 'up-%';
DELETE FROM school_import_row WHERE batch_id IN (SELECT id FROM school_import_batch WHERE file_name LIKE 'up-%');
DELETE FROM school_import_batch WHERE file_name LIKE 'up-%';
DELETE FROM staff_setup_candidate WHERE full_name LIKE 'Upload %';
CREATE TEMP TABLE up_requests ON COMMIT DROP AS SELECT DISTINCT l.weekly_fund_request_id AS id FROM weekly_fund_request_line l
  JOIN activity_schedule_cost_line c ON c.id = l.activity_budget_line_id WHERE c.activity_id LIKE 'up%';
DELETE FROM weekly_fund_request_line WHERE activity_budget_line_id IN (SELECT id FROM activity_schedule_cost_line WHERE activity_id LIKE 'up%');
DELETE FROM weekly_fund_request r WHERE id IN (SELECT id FROM up_requests)
  AND NOT EXISTS (SELECT 1 FROM weekly_fund_request_line l WHERE l.weekly_fund_request_id = r.id);
DO $$
DECLARE t record;
BEGIN
  FOR pass IN 1..3 LOOP
    FOR t IN SELECT c.table_name, c.column_name FROM information_schema.columns c JOIN information_schema.tables b USING (table_schema, table_name)
      WHERE c.table_schema = 'public' AND c.column_name IN ('activity_id', 'ssa_record_id', 'school_id') AND b.table_type = 'BASE TABLE'
      ORDER BY c.column_name = 'ssa_record_id' DESC, c.column_name = 'activity_id' DESC, c.table_name LOOP
      BEGIN
        EXECUTE format('DELETE FROM %I WHERE %I IN (SELECT id FROM %I WHERE %s)', t.table_name, t.column_name,
          CASE t.column_name WHEN 'activity_id' THEN 'activity' WHEN 'school_id' THEN 'school' ELSE 'ssa_record' END,
          CASE t.column_name WHEN 'activity_id' THEN 'id LIKE ''up%''' WHEN 'school_id' THEN 'school_id LIKE ''UPT-%'''
            ELSE 'school_id IN (SELECT id FROM school WHERE school_id LIKE ''UPT-%'')' END);
      EXCEPTION WHEN foreign_key_violation THEN NULL;
      END;
    END LOOP;
  END LOOP;
END $$;
DELETE FROM activity WHERE id LIKE 'up%';
DELETE FROM school WHERE school_id LIKE 'UPT-%';
DELETE FROM staff_profile WHERE user_id IN (SELECT id FROM "user" WHERE name LIKE 'Upload %' AND email LIKE 'pending.%');
DELETE FROM "user" WHERE name LIKE 'Upload %' AND email LIKE 'pending.%';
