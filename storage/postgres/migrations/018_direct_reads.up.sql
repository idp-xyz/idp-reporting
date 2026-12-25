-- 018 direct_reads (S31-A, docs/S31A_SCOPE.md, docs/ADR_0032_DIRECT_SOURCES.md decision 7): the rows of a read the platform made itself of a
-- database it is connected to, kept so that every page of the read, on whichever server, is of the same rows. A source product keeps its
-- own reads; a direct source has nobody else to.
--
-- A row is one read of one person. data is the rows and totals with their digest, until the read expires: the server then takes data away
-- (the application role updates and never deletes) and the sweep deletes the row, without a grace. expires_at is at most fifteen minutes
-- after the row was made, by the database's clock, whatever the server asks for.
--
-- Row-level security as on jobs and assets (007): a person's own rows, and in the worker scope every row, for the one statement that
-- takes the data of expired reads away and for the sweep.
CREATE TABLE reporting_s01.direct_reads (
  id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  data jsonb,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  expires_at timestamptz NOT NULL CHECK (expires_at <= created_at + interval '15 minutes')
);
CREATE INDEX direct_reads_owner ON reporting_s01.direct_reads (tenant, issuer, subject, created_at) WHERE data IS NOT NULL;
CREATE INDEX direct_reads_expiry ON reporting_s01.direct_reads (expires_at);
ALTER TABLE reporting_s01.direct_reads ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.direct_reads AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY worker ON reporting_s01.direct_reads AS PERMISSIVE FOR ALL TO PUBLIC
  USING (current_setting('reporting.scope', true) = 'worker')
  WITH CHECK (current_setting('reporting.scope', true) = 'worker');
-- The ledger of the sweeps says how many reads each deleted.
ALTER TABLE reporting_s01.sweeps ADD COLUMN direct_reads bigint NOT NULL DEFAULT 0 CHECK (direct_reads >= 0);
