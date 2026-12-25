-- 028 label_prints (L4, docs/L4_SCOPE.md, docs/ADR_0037_PRINT_FROM_HERE.md): the audit records the prints of labels; the object of such an
-- event is PHI's job. Nothing else is added: what was printed, with which values and what came of it is not kept here.
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel','report.print','label.print'));
