-- 025 labels, down: the labels, their versions, their releases and what became of them in PHI go with their tables (the step is refused while
-- there are any unless the loss is accepted), and so do the audit's events of labels, which 020's check does not admit. PHI keeps what it has
-- and prints it: nothing here can withdraw it any more.
DROP TABLE reporting_s01.label_messages;
DROP TABLE reporting_s01.label_releases;
DROP TABLE reporting_s01.label_versions;
DROP TABLE reporting_s01.labels;
DELETE FROM reporting_s01.audit_events WHERE object_kind = 'label';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset','file'));
