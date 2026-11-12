-- 017 issue_batches (S24-B, docs/S24B_SCOPE.md, docs/ADR_0025_ISSUE_OPERATIONS.md decision 9): the label of a batch. An issue job may carry
-- the id its client made for the batch it belongs to. The label is in the job's payload, where the request the job's key binds includes
-- it; this step gives it a column of its own, because two statements find jobs by it: the admission of a labelled job counts the jobs its
-- identity already has under the label (a batch is at most 500 of them, counted under the identity's admission lock), and GET
-- /issues?batch=... lists them. No table is added: the rows are jobs, under the policies of 007, and no role needs a new grant.
--
-- The column is NULL for a job without a label, which is every job of another kind and every job admitted before this step: such a row
-- is what it was. The check holds what the column may say: only an issue job has a label, and a label is an id of the platform's form.
--
-- A store that had this step, went down and comes up again holds labelled jobs whose column went with the step: their payloads kept the
-- label, and the column is filled from them. On a store that never had the step no payload has the key and nothing is written. A payload
-- whose label is not an id is left without one in the column: the store reads such a job as corrupt, as before, and the step is not
-- refused for it. The payloads are read first, before the column is added: reading them takes the time (one pass over the issue jobs),
-- and adding the column takes the table's exclusive lock, which this order holds only for the column, the labels found and the index.
DO $batches$
DECLARE
  ids text[];
  labels text[];
BEGIN
  SELECT coalesce(array_agg(j.id ORDER BY j.id), '{}'), coalesce(array_agg(j.data->>'Batch' ORDER BY j.id), '{}') INTO ids, labels
    FROM reporting_s01.jobs j WHERE j.kind = 'issue' AND j.data->>'Batch' ~ '^[0-9a-f]{32}$';
  ALTER TABLE reporting_s01.jobs ADD COLUMN batch text CONSTRAINT jobs_batch_check CHECK (batch IS NULL OR (kind = 'issue' AND batch ~ '^[0-9a-f]{32}$'));
  UPDATE reporting_s01.jobs j SET batch = l.batch FROM unnest(ids, labels) AS l(id, batch) WHERE j.id = l.id;
END
$batches$;
-- One index serves both statements: the labelled jobs of an identity under one label, newest first. Partial, so that it holds the
-- labelled jobs only and a job without a label costs it nothing; the count reads it alone, and the listing reads at most the 500 rows of
-- its batch, in the order it answers them. Reads and writes of jobs wait while the column is added and the index is built (a pass over the
-- table's rows, without their payloads): docs/OPERATIONS.md "Batches of issues".
CREATE INDEX jobs_identity_batch ON reporting_s01.jobs (tenant, issuer, subject, batch, created_at DESC, id DESC) WHERE batch IS NOT NULL;
