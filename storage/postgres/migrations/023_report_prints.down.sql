-- 023 report_prints, down: the audit's events of prints go, which 014's check does not admit (export the audit first if it is to be kept).
-- The step is refused while there are any, or a print job, unless the loss is accepted: a binary older than the step reads such a job as
-- corrupt.
DELETE FROM reporting_s01.audit_events WHERE action = 'report.print';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel'));
