-- A small business database of synthetic data for the demo and the browser evidence (S31-C, ADR 0032): what an operator has before the
-- platform reads it. Three tables of an imagined warehouse system, a view that joins them in the words of the business, and an account that
-- may read the view and the list of the warehouses and nothing else.
-- Run it once, by a role that may create roles and schemas, on an empty database:
--   psql -v ON_ERROR_STOP=1 -v password=... -f scripts/demo_warehouse.sql
-- Every day from six days ago to tomorrow has the same shipments, so that what a test expects of a day does not depend on the day it runs.
\set ON_ERROR_STOP 1
BEGIN;
CREATE SCHEMA warehouse;
CREATE TABLE warehouse.site (code varchar(8) PRIMARY KEY, name text NOT NULL);
CREATE TABLE warehouse.customer (id integer PRIMARY KEY, name text NOT NULL);
CREATE TABLE warehouse.shipment (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  site varchar(8) NOT NULL REFERENCES warehouse.site,
  customer_id integer NOT NULL REFERENCES warehouse.customer,
  order_no text NOT NULL,
  carrier text,
  shipped_at timestamptz NOT NULL,
  pieces integer NOT NULL,
  weight_kg numeric(12,1) NOT NULL,
  freight numeric(20,2)
);
INSERT INTO warehouse.site VALUES ('SH01', '上海一号仓'), ('SH02', '上海二号仓'), ('CD01', '成都仓');
INSERT INTO warehouse.customer VALUES (1, '华东贸易'), (2, '蓉城商贸'), (3, '远航电子');
-- One figure is past what a binary floating point number holds: 90071992547409.93 stays that, in the table, the total and the workbook.
INSERT INTO warehouse.shipment (site, customer_id, order_no, carrier, shipped_at, pieces, weight_kg, freight)
SELECT s.site, s.customer_id, to_char(d.day, 'YYMMDD') || '-' || s.no, s.carrier, (d.day + s.at) AT TIME ZONE 'Asia/Shanghai', s.pieces, s.weight_kg, s.freight
FROM (SELECT date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') + n * interval '1 day' AS day FROM generate_series(-6, 1) AS n) AS d
CROSS JOIN (VALUES
  ('SH01', 1, '101', '顺丰', time '08:15', 12, 30.5, 118.20),
  ('SH01', 2, '102', '德邦', time '10:40', 40, 210.0, 90071992547409.93),
  ('SH01', 3, '103', NULL,   time '23:30', 3, 4.2, NULL),
  ('SH02', 1, '201', '顺丰', time '09:05', 7, 18.0, 64.00),
  ('SH02', 3, '202', '中通', time '14:20', 25, 96.4, 233.10),
  ('CD01', 2, '301', '德邦', time '16:45', 9, 27.3, 88.88)
) AS s(site, customer_id, no, carrier, at, pieces, weight_kg, freight);
CREATE VIEW warehouse.shipments AS
SELECT s.site AS warehouse, s.order_no, c.name AS customer_name, s.carrier, (s.shipped_at AT TIME ZONE 'Asia/Shanghai')::date AS shipped_on,
  s.shipped_at, s.pieces, s.weight_kg, s.freight
FROM warehouse.shipment s JOIN warehouse.customer c ON c.id = s.customer_id;
COMMENT ON VIEW warehouse.shipments IS '发货明细，每行一张发货单';
COMMENT ON COLUMN warehouse.shipments.warehouse IS '仓库代码';
COMMENT ON COLUMN warehouse.shipments.order_no IS '发货单号';
COMMENT ON COLUMN warehouse.shipments.customer_name IS '客户名称';
COMMENT ON COLUMN warehouse.shipments.carrier IS '承运商；自提的没有';
COMMENT ON COLUMN warehouse.shipments.shipped_on IS '发货日期';
COMMENT ON COLUMN warehouse.shipments.shipped_at IS '发货时间';
COMMENT ON COLUMN warehouse.shipments.pieces IS '件数';
COMMENT ON COLUMN warehouse.shipments.weight_kg IS '重量（千克）';
COMMENT ON COLUMN warehouse.shipments.freight IS '运费（人民币）';
CREATE ROLE warehouse_reader LOGIN PASSWORD :'password';
GRANT USAGE ON SCHEMA warehouse TO warehouse_reader;
GRANT SELECT ON warehouse.shipments, warehouse.site TO warehouse_reader;
COMMIT;
