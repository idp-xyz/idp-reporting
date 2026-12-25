package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// The demonstration's tables fit a dataset made of every column of them, today and a week back, and each person reads their own warehouses.
func TestTheDemonstrationsTablesCanBeADataset(t *testing.T) {
	ctx, now := context.Background(), time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC) // the 25th in Shanghai
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	person := contractsim.DemoPrincipal()
	source, e := openDirect(ctx, directDemonstration, memory.New(time.Now), person.Identity, now)
	if e != nil {
		t.Fatal(e)
	}
	if source.DataClass() != r.DataClassSimulator {
		t.Error("synthetic rows say they are", source.DataClass())
	}
	relations, e := source.Relations(ctx)
	if e != nil || len(relations) != 3 {
		t.Fatal(relations, e)
	}
	for _, rel := range relations {
		columns, e := source.Describe(ctx, rel.Relation)
		if e != nil {
			t.Fatal(e)
		}
		d := direct.Definition{ID: "all", Name: "all", Relation: rel.Relation, Timezone: "Asia/Shanghai"}
		for _, c := range columns {
			col := direct.Column{ID: c.Name, Label: c.Comment, Role: "dimension", Type: "string", Source: c.Name, Nullable: c.Nullable}
			switch c.Family {
			case direct.FamilyDate:
				col.Type, d.AsOf = "date", &direct.AsOf{Column: c.Name, Match: "on"}
			case direct.FamilyInstant:
				col.Type = "datetime"
			case direct.FamilyInteger:
				col.Role, col.Type, col.Aggregation = "metric", "integer", "sum"
			case direct.FamilyDecimal:
				col.Role, col.Type, col.Scale, col.Aggregation = "metric", "decimal", 2, "sum"
			}
			if c.Name == "warehouse" {
				d.Scope = c.Name
			}
			d.Columns = append(d.Columns, col)
		}
		if !slices.ContainsFunc(d.Columns, func(c direct.Column) bool { return c.Role == "metric" }) {
			continue // the directory's own table
		}
		for subject, days := range map[string]map[string]bool{"user_a": {"2026-12-25": true, "2026-12-19": true, "2026-12-26": false}, readerSubject: {"2026-12-25": true}} {
			sc := r.SourceContext{Owner: r.Owner{Identity: r.Identity{Tenant: person.Tenant, Issuer: person.Issuer, Subject: subject}, Integration: directIntegration}, SourceTenant: "tenant_a"}
			for day, some := range days {
				if d.AsOf == nil {
					day = time.Now().In(shanghai).Format("2006-01-02") // the state now: today is the only date there is
				}
				companies := []string{"SH01"}
				if subject == "user_a" {
					companies = []string{direct.Everything}
				}
				got, e := source.Preview(ctx, sc, d, companies, day)
				if e != nil || got.Problem != nil || (len(got.Rows) > 0) != (some || d.AsOf == nil) {
					t.Fatalf("%s of %s on %s: %d rows, %+v, %v", rel.Name, subject, day, len(got.Rows), got.Problem, e)
				}
				if subject == readerSubject {
					if _, e = source.Preview(ctx, sc, d, []string{"CD01"}, day); !errors.Is(e, r.ErrDenied) {
						t.Errorf("the reader read another's warehouse: %v", e)
					}
				}
			}
		}
	}
}

// A file that is not an operator's connection stops the start, and what it says names neither the file's text nor the password.
func TestTheDirectFlagRefusesWhatIsNoConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "options.json")
	if e := os.WriteFile(path, []byte(`{"engine":"postgres","secret-word":1}`), 0o600); e != nil {
		t.Fatal(e)
	}
	for name, value := range map[string]string{"no such file": path + ".no", "not the options": path} {
		if _, e := openDirect(context.Background(), value, memory.New(time.Now), contractsim.DemoPrincipal().Identity, time.Now()); e == nil || strings.Contains(e.Error(), "secret-word") || !strings.Contains(e.Error(), "-direct") {
			t.Errorf("%s: %v", name, e)
		}
	}
}

// The product of -files starts without a table, and what one of its two modelers gives and the other confirms is what is read.
func TestTheDemosFilesAreItsPeoplesOwn(t *testing.T) {
	ctx, store, person := context.Background(), memory.New(time.Now), contractsim.DemoPrincipal()
	source, e := openFiles(store, person.Identity)
	if e != nil {
		t.Fatal(e)
	}
	if list, e := source.Relations(ctx); e != nil || len(list) != 0 || !source.Files() || source.DataClass() != r.DataClassManual {
		t.Fatal(list, e, source.DataClass())
	}
	at := func(subject, integration string) r.SourceContext {
		return r.SourceContext{Owner: r.Owner{Identity: r.Identity{Tenant: person.Tenant, Issuer: person.Issuer, Subject: subject}, Integration: integration}, SourceTenant: "tenant_a"}
	}
	for subject, want := range map[string]error{"user_a": nil, colleagueSubject: nil, readerSubject: r.ErrDenied} {
		if e = source.Keeper(ctx, at(subject, filesIntegration)); !errors.Is(e, want) {
			t.Errorf("%s: %v", subject, e)
		}
	}
	if e = source.Keeper(ctx, at("user_a", directIntegration)); !errors.Is(e, r.ErrDenied) {
		t.Error("in another product:", e)
	}
	space, value := r.Owner{Identity: r.TeamOf(person.Identity), Integration: filesIntegration}, "SH01"
	content := direct.FileContent{Columns: []direct.SourceColumn{{Name: "仓库", Type: "string", Family: direct.FamilyString}}, Rows: [][]*string{{&value}}}
	if _, e = store.SaveFile(ctx, space, r.ActorDigest(at("user_a", "").Owner.Identity), "targets", "目标", 0, content); e != nil {
		t.Fatal(e)
	}
	if _, e = store.ReleaseFile(ctx, space, r.ActorDigest(at(colleagueSubject, "").Owner.Identity), "targets", direct.Confirm, 1, 0); e != nil {
		t.Fatal(e)
	}
	if list, e := source.Relations(ctx); e != nil || len(list) != 1 || list[0].Query != "targets" {
		t.Error(list, e)
	}
}
