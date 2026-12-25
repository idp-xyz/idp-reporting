-- 021 asset_parts (S29-A to S29-C, docs/S29A_SCOPE.md, docs/ADR_0033_LARGE_RESULTS.md): what of a result is too large for its row in assets, in
-- parts beside it: the rows of a large snapshot, and the bytes of a large file; and the rows of a large read the platform made itself, beside
-- its row in direct_reads (018).
--
-- A part of a snapshot is up to a thousand consecutive rows (row_count) as JSON, compressed (gzip); a part of a file is some of its bytes as they
-- are, and its row_count is how many rows of the result went into it; a part of a read is as a snapshot's. bytes and sha256 are of what the part
-- says, uncompressed, and the asset holds the same two for every part, so that its own digest stands for all of them. The parts are written
-- before the asset, by the job that makes it, and there is no foreign key: a part without an asset is what a job left that did not finish. It
-- lives as long as the job could go on; when the asset is published its parts are given the asset's time. Once that is over the sweep deletes
-- them, without a grace. A read's are written with it and live as long as it; the server empties them when it empties the read.
--
-- Row-level security as on jobs and assets (007): a person's own rows, and in the worker scope every row, for the worker and the sweep.
CREATE TABLE reporting_s01.asset_parts (
  asset_id text NOT NULL CHECK (asset_id ~ '^[0-9a-f]{32}$'),
  number integer NOT NULL CHECK (number >= 0),
  kind text NOT NULL CHECK (kind IN ('snapshot','artifact','read')),
  tenant text NOT NULL,
  integration text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  row_count integer NOT NULL CHECK (row_count BETWEEN 0 AND 1000000),
  bytes integer NOT NULL CHECK (bytes BETWEEN 1 AND 4194304),
  sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  content bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (asset_id, number),
  CHECK (kind = 'artifact' OR (row_count BETWEEN 1 AND 1000 AND bytes <= 1048576))
);
-- The content is compressed already.
ALTER TABLE reporting_s01.asset_parts ALTER COLUMN content SET STORAGE EXTERNAL;
CREATE INDEX asset_parts_owner ON reporting_s01.asset_parts (tenant, issuer, subject, expires_at) INCLUDE (row_count);
CREATE INDEX asset_parts_expiry ON reporting_s01.asset_parts (expires_at);
ALTER TABLE reporting_s01.asset_parts ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.asset_parts AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
CREATE POLICY worker ON reporting_s01.asset_parts AS PERMISSIVE FOR ALL TO PUBLIC
  USING (current_setting('reporting.scope', true) = 'worker')
  WITH CHECK (current_setting('reporting.scope', true) = 'worker');
-- The ledger of the sweeps says how many parts each deleted.
ALTER TABLE reporting_s01.sweeps ADD COLUMN parts bigint NOT NULL DEFAULT 0 CHECK (parts >= 0);
