-- 021 asset_parts, down: the rows of the large results go with their table (the step is refused while there are any in force unless the loss is
-- accepted), and with the column what the ledger said of them. The snapshots they belong to stay and can no longer be read.
ALTER TABLE reporting_s01.sweeps DROP COLUMN parts;
DROP TABLE reporting_s01.asset_parts;
