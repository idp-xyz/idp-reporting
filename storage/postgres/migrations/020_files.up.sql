-- 020 files (S31-F, docs/S31F_SCOPE.md, docs/ADR_0012_MANUAL_DATASETS.md): the tables that people keep in the platform because no system holds
-- them. They are the tenant's shared space's alone, one set for each product, as the datasets are (019). files is one row per file: how many
-- versions it has, how often one was put in force or taken out, and which one is in force, 0 for none. A deleted file stays as a tombstone, and
-- its id is not given again. file_versions holds each version once: every row of the table (data) with its digest, how many rows there are and who
-- saved them. file_releases holds each release once.
--
-- These rows are business data and do not expire: they are there until a person removes them. That is the one change file_versions admits: the
-- policy lets an update leave no data and nothing else, so what a version says can be removed and cannot be rewritten.
CREATE TABLE reporting_s01.files (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL CHECK (subject = '~team'),
  integration text NOT NULL,
  id text NOT NULL CHECK (id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  latest integer NOT NULL CHECK (latest BETWEEN 1 AND 500),
  revision integer NOT NULL DEFAULT 0 CHECK (revision BETWEEN 0 AND 2000),
  current integer NOT NULL DEFAULT 0 CHECK (current BETWEEN 0 AND latest),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, id),
  CHECK (state = 'active' OR current = 0)
);
CREATE TABLE reporting_s01.file_versions (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  file_id text NOT NULL,
  version integer NOT NULL CHECK (version BETWEEN 1 AND 500),
  name text NOT NULL,
  row_count integer NOT NULL CHECK (row_count BETWEEN 1 AND 10000),
  data jsonb,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  saved_by text NOT NULL CHECK (saved_by ~ '^[0-9a-f]{64}$'),
  saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, file_id, version),
  FOREIGN KEY (tenant, issuer, subject, integration, file_id) REFERENCES reporting_s01.files (tenant, issuer, subject, integration, id)
);
CREATE TABLE reporting_s01.file_releases (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  file_id text NOT NULL,
  revision integer NOT NULL CHECK (revision BETWEEN 1 AND 2000),
  action text NOT NULL CHECK (action IN ('confirm','suspend')),
  version integer NOT NULL CHECK (version BETWEEN 1 AND 500),
  released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, file_id, revision),
  FOREIGN KEY (tenant, issuer, subject, integration, file_id, version) REFERENCES reporting_s01.file_versions (tenant, issuer, subject, integration, file_id, version)
);
ALTER TABLE reporting_s01.files ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.file_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.file_releases ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.files AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.file_versions AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.file_versions AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY emptied ON reporting_s01.file_versions AS PERMISSIVE FOR UPDATE TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), '') AND data IS NULL);
CREATE POLICY identity ON reporting_s01.file_releases AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.file_releases AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
-- The audit (012) records the changes and releases of files under the actions of every design, and knows their kind.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset','file'));
