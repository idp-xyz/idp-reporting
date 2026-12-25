-- 019 datasets (S31-B, docs/S31B_SCOPE.md, docs/ADR_0032_DIRECT_SOURCES.md decision 6): the datasets of the directly read products, made in
-- the platform. They are the tenant's shared space's alone (the reserved subject of reporting.TeamOf), one set for each product. datasets
-- is one row per dataset: how many versions it has, how often one was released, and which versions are published, several at once because a
-- report names the version it was made on. A deleted dataset stays as a tombstone, and its id is not given again. dataset_versions holds
-- each version once: the definition as the platform encodes it (data) with its digest, who saved it, and the texts a listing shows.
-- dataset_releases holds each publication and withdrawal once. Neither is ever updated: the application role inserts and reads them.
--
-- Row-level security as on the reports (017), without a worker's policy: a worker asks for a tenant's datasets as its shared space.
CREATE TABLE reporting_s01.datasets (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL CHECK (subject = '~team'),
  integration text NOT NULL,
  id text NOT NULL CHECK (id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  latest integer NOT NULL CHECK (latest BETWEEN 1 AND 50),
  revision integer NOT NULL DEFAULT 0 CHECK (revision BETWEEN 0 AND 200),
  published integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(published) <= 50 AND array_position(published, NULL) IS NULL AND latest >= ALL (published) AND 1 <= ALL (published)),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, id),
  CHECK (state = 'active' OR cardinality(published) = 0)
);
CREATE TABLE reporting_s01.dataset_versions (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  dataset_id text NOT NULL,
  version integer NOT NULL CHECK (version BETWEEN 1 AND 50),
  name text NOT NULL,
  description text NOT NULL,
  data jsonb NOT NULL,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  saved_by text NOT NULL CHECK (saved_by ~ '^[0-9a-f]{64}$'),
  saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, dataset_id, version),
  FOREIGN KEY (tenant, issuer, subject, integration, dataset_id) REFERENCES reporting_s01.datasets (tenant, issuer, subject, integration, id)
);
CREATE TABLE reporting_s01.dataset_releases (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  integration text NOT NULL,
  dataset_id text NOT NULL,
  revision integer NOT NULL CHECK (revision BETWEEN 1 AND 200),
  action text NOT NULL CHECK (action IN ('publish','withdraw')),
  version integer NOT NULL CHECK (version BETWEEN 1 AND 50),
  released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, integration, dataset_id, revision),
  FOREIGN KEY (tenant, issuer, subject, integration, dataset_id, version) REFERENCES reporting_s01.dataset_versions (tenant, issuer, subject, integration, dataset_id, version)
);
ALTER TABLE reporting_s01.datasets ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.dataset_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.dataset_releases ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.datasets AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.dataset_versions AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.dataset_versions AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.dataset_releases AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.dataset_releases AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
-- The audit (012) records the changes and releases of datasets under the actions of every design, and knows their kind.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset'));
