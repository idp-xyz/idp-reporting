-- 017 issue_batches, down: the index and the column go. No row is lost and no payload changes: a labelled job keeps its label in its
-- payload, and the up step fills the column from it again. The step is refused while a labelled job exists unless the loss is accepted,
-- because of what the version it goes back to can do with such a job: a binary older than this step does not know the label, so the
-- request the job's key binds is not the one it computes, and it reads the job as corrupt (INTEGRITY_FAILURE for the job's views and
-- for the issue listing of its identity; a queued one is failed at its claim). The issue records and the files are not touched.
DROP INDEX IF EXISTS reporting_s01.jobs_identity_batch;
ALTER TABLE reporting_s01.jobs DROP COLUMN batch;
