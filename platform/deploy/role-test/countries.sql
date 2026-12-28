-- Test data only: Kenya, Rwanda and Ethiopia join the region Uganda is in.
INSERT INTO org_structure.region_country (region_id, country_id, starts_on, added_by, added_at)
SELECT u.region_id, c.id, u.starts_on, u.added_by, now()
FROM org_structure.region_country u JOIN country_registry.country h ON h.id = u.country_id AND h.code = 'UG', country_registry.country c
WHERE u.ends_on IS NULL AND c.code IN ('KE', 'RW', 'ET')
  AND NOT EXISTS (SELECT 1 FROM org_structure.region_country x WHERE x.country_id = c.id AND x.ends_on IS NULL);
