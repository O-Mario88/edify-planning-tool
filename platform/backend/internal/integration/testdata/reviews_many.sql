-- A second organisation of the first one's name, holding sixty schools.
INSERT INTO partner SELECT (jsonb_populate_record(NULL::partner, to_jsonb(p) || '{"id": "rvtwin", "user_id": null, "email": null}')).*
FROM partner p WHERE p.id = (SELECT partner_id FROM partner_assignment WHERE id = 'rvas1');
INSERT INTO partner_assignment SELECT (jsonb_populate_record(NULL::partner_assignment, to_jsonb(o) || jsonb_build_object('id', 'rvmany' || s.n, 'school_id', s.id, 'partner_id', 'rvtwin'))).*
FROM partner_assignment o, (SELECT s.id, row_number() OVER (ORDER BY s.id) n FROM school s
  WHERE s.deleted_at IS NULL AND s.school_type = 'client' AND s.id <> 'rvchamp' AND s.account_owner_id = (SELECT account_owner_id FROM school WHERE id = (SELECT school_id FROM partner_assignment WHERE id = 'rvas1'))
  ORDER BY s.id LIMIT 60) s WHERE o.id = 'rvas1';
