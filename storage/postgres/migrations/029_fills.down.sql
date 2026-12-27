-- 029 fills, down: what people filled in goes, with the audit's events of the documents made of it, which 028's check does not admit (export the
-- audit first if it is to be kept). The step is refused while there is either unless the loss is accepted. The templates that people fill in stay
-- in the designs; a binary older than this step cannot read a space that has one (docs/OPERATIONS.md).
DELETE FROM reporting_s01.audit_events WHERE action = 'fill.output' OR object_kind = 'fill';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_action_check
  CHECK (action IN ('design.change','design.release','issue.submit','export.submit','artifact.download','role.refused','schedule.change','schedule.run','issue.cancel','report.print','label.print'));
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset','file','label'));
ALTER TABLE reporting_s01.erasures DROP COLUMN fills;
DROP TABLE reporting_s01.fills;
