-- Everything record_pages.sql put there, and what the pages' own actions
-- then wrote about it.
DELETE FROM audit_log WHERE id LIKE 'rpa%' AND seq IS NULL;
DELETE FROM partner_payment WHERE activity_id LIKE 'rp%';
DELETE FROM partner_invoice_item WHERE id LIKE 'rp%';
DELETE FROM partner_invoice WHERE id LIKE 'rp%';
DELETE FROM monthly_budget_submission_snapshot WHERE id LIKE 'rp%';
DELETE FROM monthly_work_plan_budget WHERE id LIKE 'rp%';
DO $$
DECLARE t record;
BEGIN
  -- Children before parents: each table naming an activity, then again for
  -- any row another of them still held.
  FOR pass IN 1..3 LOOP
    FOR t IN SELECT c.table_name FROM information_schema.columns c JOIN information_schema.tables b USING (table_schema, table_name)
      WHERE c.table_schema = 'public' AND c.column_name = 'activity_id' AND b.table_type = 'BASE TABLE' LOOP
      BEGIN
        EXECUTE format('DELETE FROM %I WHERE activity_id LIKE %L', t.table_name, 'rp%');
      EXCEPTION WHEN foreign_key_violation THEN NULL;
      END;
    END LOOP;
  END LOOP;
END $$;
DELETE FROM activity WHERE id LIKE 'rp%';
