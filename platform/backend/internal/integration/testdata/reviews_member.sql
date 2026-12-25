-- A partner's field officer who does not lead the team, given one school.
INSERT INTO "user" SELECT (jsonb_populate_record(NULL::"user", to_jsonb(u) || '{"id": "rvmember", "email": "rvmember@example.org", "name": "Review Member", "roles": ["PartnerFieldOfficer"], "active_role": "PartnerFieldOfficer"}')).*
FROM "user" u WHERE u.email = 'partner@edify.org';
INSERT INTO partner_member (id, created_at, updated_at, name, role, title, phone, email, active, partner_id, user_id)
SELECT 'rvmember', now(), now(), 'Review Member', 'staff', '', '', '', true, p.id, 'rvmember' FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org';
INSERT INTO partner_school_member (id, created_at, updated_at, member_id, partner_id, school_id)
SELECT 'rvmember', now(), now(), 'rvmember', partner_id, school_id FROM partner_assignment WHERE id = 'rvas1';
