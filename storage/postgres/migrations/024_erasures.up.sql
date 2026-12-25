-- 024 erasures (S33-A, docs/S33A_SCOPE.md, docs/ADR_0026_RESULT_LIFETIME.md): the record of what an operator deleted before its time, one row
-- for each run of `reporting-migrate erase`: whose results (a tenant's; one person's or one product's when that was said), whether the issued
-- documents were among them, who ran it, and the counts. A row is written before anything is deleted, and every transaction that deletes adds
-- to it what it deleted. finished_at is absent while it runs, and of one that did not come to its end; complete says that nothing of the scope
-- was left. No id of a result, no value.
--
-- Row-level security: a row names a person, and nothing of the platform shows it to anybody, so only the worker scope reads and writes it.
CREATE TABLE reporting_s01.erasures (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL DEFAULT clock_timestamp(),
  run_by text NOT NULL CHECK (run_by <> ''),
  tenant text NOT NULL CHECK (tenant <> ''),
  issuer text NOT NULL CHECK (issuer <> ''),
  subject text CHECK (subject <> ''),
  integration text CHECK (integration <> ''),
  issued boolean NOT NULL,
  artifacts bigint NOT NULL DEFAULT 0 CHECK (artifacts >= 0),
  snapshots bigint NOT NULL DEFAULT 0 CHECK (snapshots >= 0),
  parts bigint NOT NULL DEFAULT 0 CHECK (parts >= 0),
  direct_reads bigint NOT NULL DEFAULT 0 CHECK (direct_reads >= 0),
  jobs bigint NOT NULL DEFAULT 0 CHECK (jobs >= 0),
  objects bigint NOT NULL DEFAULT 0 CHECK (objects >= 0),
  finished_at timestamptz,
  complete boolean NOT NULL DEFAULT false,
  CHECK (NOT complete OR finished_at IS NOT NULL)
);
ALTER TABLE reporting_s01.erasures ENABLE ROW LEVEL SECURITY;
CREATE POLICY worker ON reporting_s01.erasures AS PERMISSIVE FOR ALL TO PUBLIC
  USING (current_setting('reporting.scope', true) = 'worker')
  WITH CHECK (current_setting('reporting.scope', true) = 'worker');
