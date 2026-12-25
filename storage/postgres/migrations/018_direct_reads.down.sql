-- 018 direct_reads, down: the kept reads go with their table (the step is refused while there are any unless the loss is accepted: a read
-- lasts minutes, so waiting is enough), and with the column what the ledger said of them.
ALTER TABLE reporting_s01.sweeps DROP COLUMN direct_reads;
DROP TABLE reporting_s01.direct_reads;
