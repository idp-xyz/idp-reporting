-- 027 run_retention, down: the ledger of the sweeps forgets how many runs and deleted schedules each sweep deleted, and the two indexes go.
-- What a sweep has deleted does not come back; what is there stays, and nothing deletes it any more.
DROP INDEX reporting_s01.schedules_deleted;
DROP INDEX reporting_s01.schedule_runs_settled;
ALTER TABLE reporting_s01.sweeps DROP COLUMN schedules;
ALTER TABLE reporting_s01.sweeps DROP COLUMN runs;
