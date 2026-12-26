-- Everything reviews.sql put there, and what deciding on it then wrote.
DO $$
DECLARE t record;
BEGIN
  -- Children before parents: each table naming an activity, then again for
  -- any row another of them still held.
  FOR pass IN 1..3 LOOP
    DELETE FROM ia_verification_comment WHERE verification_id IN (SELECT id FROM ia_verification WHERE activity_id LIKE 'rv%');
    DELETE FROM ia_verification_checklist WHERE verification_id IN (SELECT id FROM ia_verification WHERE activity_id LIKE 'rv%');
    DELETE FROM ia_returned_reason WHERE verification_id IN (SELECT id FROM ia_verification WHERE activity_id LIKE 'rv%');
    DELETE FROM ia_verification_decision WHERE verification_id IN (SELECT id FROM ia_verification WHERE activity_id LIKE 'rv%');
    FOR t IN SELECT c.table_name FROM information_schema.columns c JOIN information_schema.tables b USING (table_schema, table_name)
      WHERE c.table_schema = 'public' AND c.column_name = 'activity_id' AND b.table_type = 'BASE TABLE' LOOP
      BEGIN
        EXECUTE format('DELETE FROM %I WHERE activity_id LIKE %L', t.table_name, 'rv%');
      EXCEPTION WHEN foreign_key_violation THEN NULL;
      END;
    END LOOP;
  END LOOP;
END $$;
DELETE FROM partner_assignment WHERE id LIKE 'rv%';
DELETE FROM activity WHERE id LIKE 'rv%';
DELETE FROM school WHERE id = 'rvchamp';
DELETE FROM partner_school_member WHERE id LIKE 'rv%';
DELETE FROM partner_member WHERE id LIKE 'rv%';
DELETE FROM partner WHERE id = 'rvtwin';
DELETE FROM "user" WHERE id = 'rvmember';
