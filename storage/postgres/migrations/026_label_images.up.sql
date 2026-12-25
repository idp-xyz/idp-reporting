-- 026 label_images (L3, docs/L3_SCOPE.md, docs/ADR_0035_LABELS_AND_PHI.md decision 5): the pictures on labels, the tenant's shared space's alone, as
-- the labels are (025). An image is kept once: data is what sha256 is of, and it never changes. A deleted image keeps its row, without its
-- bytes, because the application role deletes no row; the store refuses to delete one that a version of a label names.
CREATE TABLE reporting_s01.label_images (
  tenant text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL CHECK (subject = '~team'),
  id text NOT NULL CHECK (id ~ '^[0-9a-f]{32}$'),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','deleted')),
  sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  format text NOT NULL CHECK (format IN ('png','jpeg')),
  width integer NOT NULL CHECK (width BETWEEN 1 AND 2000),
  height integer NOT NULL CHECK (height BETWEEN 1 AND 2000),
  data bytea NOT NULL CHECK (octet_length(data) <= 524288),
  saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant, issuer, subject, id),
  CHECK ((state = 'deleted') = (octet_length(data) = 0))
);
-- The content is compressed already.
ALTER TABLE reporting_s01.label_images ALTER COLUMN data SET STORAGE EXTERNAL;
CREATE UNIQUE INDEX label_images_once ON reporting_s01.label_images (tenant, issuer, subject, sha256) WHERE state = 'active';
ALTER TABLE reporting_s01.label_images ENABLE ROW LEVEL SECURITY;
CREATE POLICY identity ON reporting_s01.label_images AS PERMISSIVE FOR ALL TO PUBLIC
  USING (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''))
  WITH CHECK (tenant = nullif(current_setting('reporting.tenant', true), '') AND issuer = nullif(current_setting('reporting.issuer', true), '') AND subject = nullif(current_setting('reporting.subject', true), ''));
