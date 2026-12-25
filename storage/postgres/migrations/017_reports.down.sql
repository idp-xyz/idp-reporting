-- 017 reports, down: the reports, their versions and their releases go with their tables (the step is refused while there are any unless the
-- loss is accepted), and so do the audit's events of reports, which 013's check does not admit (export the audit first if it is to be kept).
DROP TABLE reporting_s01.report_releases;
DROP TABLE reporting_s01.report_versions;
DROP TABLE reporting_s01.reports;
DELETE FROM reporting_s01.audit_events WHERE object_kind = 'report';
ALTER TABLE reporting_s01.audit_events DROP CONSTRAINT audit_events_object_kind_check;
ALTER TABLE reporting_s01.audit_events ADD CONSTRAINT audit_events_object_kind_check
  CHECK (object_kind IN ('layout','dashboard','template','background','image','issue','export','artifact','route','schedule'));
