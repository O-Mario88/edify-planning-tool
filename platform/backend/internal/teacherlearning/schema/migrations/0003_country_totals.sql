-- What the copies of Edify that other countries keep sent of their teachers'
-- online learning: one row a country and fiscal year, counts only.
CREATE TABLE teacher_learning.country_total (
  country_id uuid NOT NULL,
  fy varchar(16) NOT NULL,
  figures jsonb NOT NULL,
  at timestamptz NOT NULL,
  PRIMARY KEY (country_id, fy)
);
GRANT SELECT, INSERT, UPDATE ON teacher_learning.country_total TO edify_teacher_rw;

-- The gateway asks which version is there before it sends or exchanges
-- anything.
GRANT SELECT ON teacher_learning.schema_migration TO edify_teacher_rw;
