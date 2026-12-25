-- 023 report_prints (S32-A, docs/S32A_SCOPE.md, docs/ADR_0034_DAILY_PRINTING.md decision 8): the audit records the prints of a report's
-- documents. Nothing else is added: a print is an export job, its file an artifact.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel','report.print'));
