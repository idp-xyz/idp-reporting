-- 027 run_retention (S16-C, docs/S16C_SCOPE.md, ADR 0020's second amendment, item 2): the sweep deletes the runs of scheduled reports that
-- ended long enough ago and the deleted schedules that have no run left (storage/postgres/sweep.go says which). The step deletes nothing:
-- the first sweep after it does. The ledger of the sweeps says how many of each a sweep deleted, and two indexes hold the rows a sweep looks
-- at in the order it takes them, however many runs the platform keeps. The sweep role needs UPDATE and DELETE on both tables
-- (reporting-migrate roles --sweep-role after `up`); the application role still never deletes.
ALTER TABLE reporting_s01.sweeps ADD COLUMN runs bigint NOT NULL DEFAULT 0 CHECK (runs >= 0);
ALTER TABLE reporting_s01.sweeps ADD COLUMN schedules bigint NOT NULL DEFAULT 0 CHECK (schedules >= 0);
CREATE INDEX schedule_runs_settled ON reporting_s01.schedule_runs (finished_at, id)
  WHERE state IN ('succeeded','failed','refused','cancelled') AND delivery IN ('none','delivered','failed');
CREATE INDEX schedules_deleted ON reporting_s01.schedules (updated_at, id) WHERE state = 'deleted';
