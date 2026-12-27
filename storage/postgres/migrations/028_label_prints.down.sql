-- 028 label_prints, down: the audit's events of label prints go, which 023's check does not admit (export the audit first if it is to be
-- kept). The step is refused while there are any unless the loss is accepted: they are the only record of who printed a label.
DELETE FROM reporting_s01.audit_events WHERE action = 'label.print';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel','report.print'));
