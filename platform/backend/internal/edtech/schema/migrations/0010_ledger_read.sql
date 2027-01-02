-- The gateway and the platform's health page ask whether the schema is at
-- this build's version. Without this the health page says it could not tell.
GRANT SELECT ON edtech.schema_migration TO edify_edtech_rw;
