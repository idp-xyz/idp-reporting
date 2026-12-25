-- 019 datasets, down: the datasets made in the platform, their versions and their releases go with their tables (the step is refused while
-- there are any unless the loss is accepted), and so do the audit's events of datasets, which 017's check does not admit. Results made from
-- them stay until their time and can no longer be shown: whom they may be shown to was asked of these tables.
DROP TABLE reporting_s01.dataset_releases;
DROP TABLE reporting_s01.dataset_versions;
DROP TABLE reporting_s01.datasets;
DELETE FROM reporting_s01.audit_events WHERE object_kind = 'dataset';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule','report'));
