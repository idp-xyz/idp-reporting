-- 025 labels (L2, docs/L2_SCOPE.md, docs/ADR_0035_LABELS_AND_PHI.md decisions 6 and 9): the labels designed here and printed by PHI. They are
-- the tenant's shared space's alone (the reserved subject of reporting.TeamOf). labels is one row per label: how many versions it has and how
-- often one was released; a deleted label stays as a tombstone. label_versions holds each version once: the template as the platform encodes it
-- (data) with its digest, its name and who saved it. label_releases holds each publication and withdrawal once, with who made it. Neither is
-- ever updated: the application role inserts and reads them.
--
-- label_messages is what PHI is to be told of a version and what came of it, one row for each version that was ever published, written in the
-- transaction of the release. source and schema are the label as it was converted when it was published, byte for byte what checksum covers, so
-- that sending it again sends the same; a version that was withdrawn or that PHI refused keeps neither. reached says that PHI answered at least once that it has the version.
-- A sender holds a message by generation and lease_until, as a scheduler holds a run (013).
--
-- Row-level security: labels, versions and releases as on the datasets (019). The messages have the worker's policy besides, as the runs have.
CREATE TABLE reporting_s01.labels (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL CHECK (subject = '~team'),
  id text NOT NULL CHECK (id ~ '^[0-9a-f]{32}$'),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  latest integer NOT NULL CHECK (latest BETWEEN 1 AND 50),
  revision integer NOT NULL DEFAULT 0 CHECK (revision BETWEEN 0 AND 250),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, id)
);
CREATE TABLE reporting_s01.label_versions (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  label_id text NOT NULL,
  version integer NOT NULL CHECK (version BETWEEN 1 AND 50),
  name text NOT NULL CHECK (name <> ''),
  data jsonb NOT NULL,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  saved_by text NOT NULL CHECK (saved_by ~ '^[0-9a-f]{64}$'),
  saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, label_id, version),
  FOREIGN KEY (tenant, issuer, subject, label_id) REFERENCES reporting_s01.labels (tenant, issuer, subject, id)
);
CREATE TABLE reporting_s01.label_releases (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  label_id text NOT NULL,
  revision integer NOT NULL CHECK (revision BETWEEN 1 AND 250),
  action text NOT NULL CHECK (action IN ('publish','withdraw')),
  version integer NOT NULL,
  released_by text NOT NULL CHECK (released_by ~ '^[0-9a-f]{64}$'),
  released_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, label_id, revision),
  FOREIGN KEY (tenant, issuer, subject, label_id, version) REFERENCES reporting_s01.label_versions (tenant, issuer, subject, label_id, version)
);
CREATE TABLE reporting_s01.label_messages (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  label_id text NOT NULL,
  version integer NOT NULL,
  name text NOT NULL CHECK (name <> ''),
  action text NOT NULL CHECK (action IN ('publish','withdraw')),
  state text NOT NULL CHECK (state IN ('waiting','done','refused')),
  source text NOT NULL,
  schema text NOT NULL,
  compiler_version text NOT NULL,
  checksum text NOT NULL CHECK (checksum ~ '^sha256:[0-9a-f]{64}$'),
  reached boolean NOT NULL DEFAULT false,
  code text NOT NULL DEFAULT '' CHECK (length(code) <= 64),
  reason text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  generation bigint NOT NULL DEFAULT 1,
  lease_until timestamptz,
  asked_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  settled_at timestamptz,
  PRIMARY KEY (tenant, issuer, subject, label_id, version),
  FOREIGN KEY (tenant, issuer, subject, label_id, version) REFERENCES reporting_s01.label_versions (tenant, issuer, subject, label_id, version),
  CHECK ((state = 'waiting') = (settled_at IS NULL)),
  CHECK (state <> 'refused' OR action = 'publish'),
  CHECK ((action = 'publish' AND state <> 'refused') OR (source = '' AND schema = ''))
);
CREATE INDEX label_messages_waiting ON reporting_s01.label_messages (check_at) WHERE state = 'waiting';
ALTER TABLE reporting_s01.labels ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.label_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.label_releases ENABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.label_messages ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.labels AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.label_versions AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.label_versions AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.label_releases AS PERMISSIVE FOR SELECT TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY space ON reporting_s01.label_releases AS PERMISSIVE FOR INSERT TO PUBLIC
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY identity ON reporting_s01.label_messages AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY worker ON reporting_s01.label_messages AS PERMISSIVE FOR ALL TO PUBLIC
  USING (current_setting('reporting.scope', true) = 'worker')
  WITH CHECK (current_setting('reporting.scope', true) = 'worker');
-- The audit (012) records the changes and releases of labels under the actions of every design, and knows their kind.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset','file','label'));
