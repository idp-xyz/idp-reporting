package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"time"

	"idp.local/reporting/adapters/direct"
	directapi "idp.local/reporting/adapters/direct/api"
	"idp.local/reporting/adapters/direct/files"
	"idp.local/reporting/adapters/direct/mysql"
	"idp.local/reporting/adapters/direct/pgsql"
	r "idp.local/reporting/reporting"
)

// The demo's product that the platform reads itself (S31-C, ADR 0032): with -direct demonstration a few synthetic tables in memory, with
// -direct FILE a real database, by the same options object an operator writes for a connection of reporting-server. It starts without
// a dataset: what the demo shows is a modeler making one.
const (
	directIntegration   = "warehouse-direct-demo"
	directDemonstration = "demonstration"
	// With -files, one more: a product with no system behind it, whose tables are what people give the platform (S31-F, ADR 0012). It starts
	// without a table.
	filesIntegration = "manual-files-demo"
)

// readsItself says whether one of the products is read by the platform itself.
func readsItself(integrations []string) bool {
	return slices.Contains(integrations, directIntegration) || slices.Contains(integrations, filesIntegration)
}

// directRights are the warehouses each person of the demo may read of either product, as a bindings file would say them.
var directRights = map[string][]string{"user_a": {direct.Everything}, colleagueSubject: {direct.Everything}, readerSubject: {"SH01"}}

// datasetStore is what the demo's store does for a direct source: its datasets, and the prepared reads.
type datasetStore interface {
	direct.DatasetStore
	direct.FileStore
	direct.ReadStore
}

// openDirect answers the direct source of the -direct flag, on the demo's store.
func openDirect(ctx context.Context, value string, store r.Repository, p r.Identity, now time.Time) (*direct.Source, error) {
	var source *direct.Source
	if value == directDemonstration {
		source = direct.New(demoTables(now), []string{"warehouse"}, nil, &direct.DirectoryOptions{Relation: direct.Relation{Schema: "warehouse", Name: "warehouses"}, ID: "code", Name: "name"}, nil)
	} else {
		options, e := os.ReadFile(value)
		if e != nil {
			return nil, errors.New("-direct must be `demonstration` or the path of a readable file with the connection's options")
		}
		a, e := direct.Factory(map[string]direct.Open{pgsql.Engine: pgsql.Open, mysql.Engine: mysql.Open, direct.APIEngine: directapi.Open})(json.RawMessage(options), os.Getenv)
		if e != nil {
			return nil, fmt.Errorf("-direct: %w", e)
		}
		source = a.(*direct.Source)
		asked, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if e = source.Check(asked); e != nil {
			source.Close()
			if errors.Is(e, direct.ErrWritable) {
				return nil, errors.New("-direct: the account must only read")
			}
			return nil, errors.New("-direct: the database cannot be asked")
		}
	}
	return onPlatform(source, directIntegration, store, p)
}

// openFiles answers the source of the -files flag: what people give the platform, in the demo's store.
func openFiles(store r.Repository, p r.Identity) (*direct.Source, error) {
	backend, e := files.Open(direct.Access{})
	if e != nil {
		return nil, e
	}
	return onPlatform(direct.New(backend, nil, nil, nil, nil), filesIntegration, store, p)
}

// onPlatform gives a source what the platform keeps for it: its datasets, its prepared reads, its files, and who may read which rows.
func onPlatform(source *direct.Source, integration string, store r.Repository, p r.Identity) (*direct.Source, error) {
	kept, ok := store.(datasetStore)
	if !ok {
		source.Close()
		return nil, errors.New("-direct and -files need a store that keeps datasets")
	}
	e := source.UsePlatform(direct.Platform{SourceTenant: "tenant_a", Reads: kept, Datasets: direct.StoredDatasets(kept, p.Issuer),
		Shelf: direct.Shelf{Store: kept, Space: r.Owner{Identity: r.TeamOf(p), Integration: integration}},
		Rights: func(o r.Owner) (direct.Rights, bool) {
			list, ok := directRights[o.Subject]
			if !ok || o.Integration != integration {
				return direct.Rights{}, false
			}
			if slices.Contains(list, direct.Everything) {
				return direct.Rights{All: true}, true
			}
			return direct.Rights{Companies: list}, true
		},
		Report: func(f direct.Failure) {
			log.Printf("direct read failed: dataset=%s@%s code=%s column=%s", f.Dataset.ID, f.Dataset.Version, f.Code, f.Column)
		}})
	if e != nil {
		source.Close()
		return nil, e
	}
	return source, nil
}

// demoTables are the synthetic tables: a week of shipments up to the start of the demo, the stock at this moment, and the warehouses.
func demoTables(now time.Time) *direct.Tables {
	zone, _ := time.LoadLocation("Asia/Shanghai")
	text := func(s string) *string { return &s }
	column := func(name, kind string, family direct.Family, nullable bool, comment string) direct.SourceColumn {
		return direct.SourceColumn{Name: name, Type: kind, Family: family, Nullable: nullable, Comment: comment}
	}
	relation := func(name, kind, comment string) direct.SourceRelation {
		return direct.SourceRelation{Relation: direct.Relation{Schema: "warehouse", Name: name}, Kind: kind, Comment: comment}
	}
	warehouses := [][]*string{{text("SH01"), text("上海一号仓")}, {text("SH02"), text("上海二号仓")}, {text("CD01"), text("成都仓")}}
	carriers, customers := []string{"顺丰", "德邦", "中通", ""}, []string{"华东贸易", "蓉城商贸", "远航电子", "新禾食品", "百川医药"}
	shipments, stock := [][]*string{}, [][]*string{}
	n := 0
	for day := 6; day >= 0; day-- {
		date := now.In(zone).AddDate(0, 0, -day)
		for w, warehouse := range warehouses {
			for k := range 3 + (day+w)%3 {
				n++
				at := time.Date(date.Year(), date.Month(), date.Day(), 8+2*k, (7*n)%60, 0, 0, zone).UTC().Format("2006-01-02T15:04:05Z")
				var carrier, freight *string
				if c := carriers[n%len(carriers)]; c != "" { // a shipment the customer fetches has no carrier and no freight
					carrier, freight = text(c), text(fmt.Sprintf("%d.%02d", 38+(n*17)%240, (n*35)%100))
				}
				shipments = append(shipments, []*string{warehouse[0], text(fmt.Sprintf("SO-%05d", 10000+n)), text(customers[n%len(customers)]), carrier, text(date.Format("2006-01-02")), text(at), text(fmt.Sprint(1 + (n*5)%40)), text(fmt.Sprintf("%d.%d", 2+(n*13)%90, n%10)), freight})
			}
		}
	}
	for w, warehouse := range warehouses {
		for i, item := range []string{"纸箱 A3", "打包带", "气泡膜", "托盘"} {
			stock = append(stock, []*string{warehouse[0], text(fmt.Sprintf("M-%03d", i+1)), text(item), text(fmt.Sprint((w + 1) * (i + 2) * 37)), text(fmt.Sprintf("%d.%02d", 1+i*12, (i*25)%100))})
		}
	}
	return &direct.Tables{Class: r.DataClassSimulator, List: []direct.Table{
		{Relation: relation("shipments", "view", "发货明细，每行一张发货单"), Rows: shipments, Columns: []direct.SourceColumn{
			column("warehouse", "varchar(8)", direct.FamilyString, false, "仓库代码"), column("order_no", "text", direct.FamilyString, false, "发货单号"),
			column("customer_name", "text", direct.FamilyString, false, "客户名称"), column("carrier", "text", direct.FamilyString, true, "承运商；自提的没有"),
			column("shipped_on", "date", direct.FamilyDate, false, "发货日期"), column("shipped_at", "timestamptz", direct.FamilyInstant, false, "发货时间"),
			column("pieces", "int4", direct.FamilyInteger, false, "件数"), column("weight_kg", "numeric(12,1)", direct.FamilyDecimal, false, "重量（千克）"),
			column("freight", "numeric(12,2)", direct.FamilyDecimal, true, "运费（人民币）")}},
		{Relation: relation("stock", "table", "当前库存"), Rows: stock, Columns: []direct.SourceColumn{
			column("warehouse", "varchar(8)", direct.FamilyString, false, "仓库代码"), column("item_no", "text", direct.FamilyString, false, "物料号"), column("item_name", "text", direct.FamilyString, false, "物料名称"),
			column("on_hand", "int4", direct.FamilyInteger, false, "在库数量"), column("unit_cost", "numeric(12,2)", direct.FamilyDecimal, false, "单位成本")}},
		{Relation: relation("warehouses", "table", "仓库"), Rows: warehouses, Columns: []direct.SourceColumn{
			column("code", "varchar(8)", direct.FamilyString, false, "仓库代码"), column("name", "text", direct.FamilyString, false, "仓库名称")}},
	}}
}
