-- 020 files, down: the files people keep in the platform go with their tables, and the platform holds the only copy it knows of (the step is refused
-- while there are any unless the loss is accepted), and so do the audit's events of files, which 019's check does not admit. Results made from
-- them stay until their time.
DROP TABLE reporting_s01.file_releases;
DROP TABLE reporting_s01.file_versions;
DROP TABLE reporting_s01.files;
DELETE FROM reporting_s01.audit_events WHERE object_kind = 'file';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report','dataset'));
