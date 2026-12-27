-- 029 fills (docs/ADR_0041_FILL_IN_TEMPLATES.md): what people type into the templates that ask for values instead of reading them. A row is one
-- person's record: head is what a listing shows (its name, the template, how many documents), data what was typed, data_sha256 the digest of the
-- two as they are stored. It has no end of its own. A deleted one is emptied at once and its row is used again by the person's next record,
-- because the application role never deletes; `reporting-migrate erase` of a person or of a tenant deletes the rows, and the record of the
-- erasures counts them. The sweep role needs UPDATE and DELETE on the table (reporting-migrate roles --sweep-role after `up`).
--
-- Row-level security as on the schedules (013): a connection sees and writes the rows of the identity it says it works for; the worker scope
-- those of everybody, for the erasure.
CREATE TABLE reporting_s01.fills (
  id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL CHECK (subject <> '~team'),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  revision integer NOT NULL DEFAULT 1 CHECK (revision >= 1),
  head jsonb NOT NULL,
  data jsonb NOT NULL,
  data_sha256 text NOT NULL CHECK (data_sha256 ~ '^[0-9a-f]{64}$'),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  CHECK (state = 'active' OR (head = '{}'::jsonb AND data = '[]'::jsonb))
);
CREATE INDEX fills_identity_updated ON reporting_s01.fills (tenant, issuer, subject, updated_at DESC, id DESC);
ALTER TABLE reporting_s01.fills ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.fills AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY worker ON reporting_s01.fills AS PERMISSIVE FOR ALL TO PUBLIC
  USING (current_setting('reporting.scope', true) = 'worker')
  WITH CHECK (current_setting('reporting.scope', true) = 'worker');
ALTER TABLE reporting_s01.erasures ADD COLUMN fills bigint NOT NULL DEFAULT 0 CHECK (fills >= 0);
-- The audit records that a document was made of a record; what was typed is not in it.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel','report.print','label.print','fill.output'));
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset','file','label','fill'));
