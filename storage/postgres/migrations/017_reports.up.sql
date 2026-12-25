-- 017 reports (S28-A, docs/S28A_SCOPE.md, docs/ADR_0031_THE_REPORT.md decision 7): the reports of every space, a person's own and the tenant's
-- shared one (whose owner is the reserved subject of reporting.TeamOf, as in designs). reports is one row per report: which space it is in,
-- how many versions it has, how often it was released and which version is published. A deleted report stays as a tombstone (the application
-- role never deletes). report_versions holds each version once: the report as reporting encodes it (data) with its digest, who saved it, and
-- the texts and the dataset a listing shows, so that a listing of a space reads no document. report_releases holds each publication and
-- withdrawal once. Neither is ever updated: the application role inserts into them and reads them.
--
-- Row-level security as on designs, without a worker's policy: no worker reads a report across identities. A version or a release is
-- inserted only for a report the connection can see, which is one of its own space.
CREATE TABLE reporting_s01.reports (
  id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  dataset_id text NOT NULL,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  latest integer NOT NULL CHECK (latest BETWEEN 1 AND 50),
  revision integer NOT NULL DEFAULT 0 CHECK (revision BETWEEN 0 AND 200),
  published integer NOT NULL DEFAULT 0 CHECK (published BETWEEN 0 AND latest),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  CHECK (state = 'active' OR published = 0)
);
CREATE INDEX reports_space ON reporting_s01.reports (tenant, issuer, subject) WHERE state = 'active';
CREATE TABLE reporting_s01.report_versions (
  report_id text NOT NULL REFERENCES reporting_s01.reports (id),
  version integer NOT NULL CHECK (version BETWEEN 1 AND 50),
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  name text NOT NULL,
  folder text NOT NULL,
  description text NOT NULL,
  dataset_version text NOT NULL,
  data jsonb NOT NULL,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  saved_by text NOT NULL CHECK (saved_by = '' OR saved_by ~ '^[0-9a-f]{64}$'),
  saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (report_id, version)
);
CREATE TABLE reporting_s01.report_releases (
  report_id text NOT NULL REFERENCES reporting_s01.reports (id),
  revision integer NOT NULL CHECK (revision BETWEEN 1 AND 200),
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  action text NOT NULL CHECK (action IN ('publish','withdraw')),
  version integer NOT NULL CHECK ((action = 'publish') = (version >= 1)),
  released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (report_id, revision)
);
ALTER TABLE reporting_s01.reports ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.report_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.report_releases ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.reports AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.report_versions AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY report_owner ON reporting_s01.report_versions AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), '')
    AND EXISTS (SELECT 1 FROM reporting_s01.reports p WHERE p.id = report_versions.report_id AND p.tenant = report_versions.tenant AND p.issuer = report_versions.issuer AND p.subject = report_versions.subject));
CREATE POLICY identity ON reporting_s01.report_releases AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY report_owner ON reporting_s01.report_releases AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), '')
    AND EXISTS (SELECT 1 FROM reporting_s01.reports p WHERE p.id = report_releases.report_id AND p.tenant = report_releases.tenant AND p.issuer = report_releases.issuer AND p.subject = report_releases.subject));
-- The audit (012) records the changes and releases of reports under the actions of every design, and knows their kind.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report'));
