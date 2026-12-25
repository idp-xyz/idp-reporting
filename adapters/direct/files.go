package direct

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"time"

	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

// The files of a product whose tables people keep themselves (S31-F, docs/S31F_SCOPE.md, ADR 0012): each version holds every row of the table as it
// was given, and is never changed. One version at a time is in force, put there by another person than the one who saved it; reads see that one
// and no other. A file belongs to the tenant's shared space of the product, as its datasets do.

// The bounds of a product's files.
const (
	MaxFiles        = 100 // that are not deleted
	MaxFileVersions = 500 // of one file
	MaxFileReleases = 2000
	MaxFileRows     = 10000 // of one version
	MaxFileColumns  = 200
	MaxFileBytes    = 4 << 20 // of one version's content as it is encoded
)

// FileContent is a table as a version keeps it: its columns, and the rows in the raw forms Select reads.
type FileContent struct {
	Columns []SourceColumn `json:"columns"`
	Rows    [][]*string    `json:"rows"`
}

// FileEntry is one version. Emptied: its content was removed, and that there were so many rows, and who saved them, stays.
type FileEntry struct {
	Version int
	Name    string
	Rows    int
	SavedBy string // reporting.ActorDigest
	SavedAt time.Time
	Emptied bool
	Content FileContent // nothing when it was emptied, and where only the entry is asked for
}

// FileSummary is what a listing says of a file. Current is the version in force, 0 for none.
type FileSummary struct {
	ID       string
	Name     string
	Latest   int
	Current  int
	Revision int
	Rows     int // of the latest version
	SavedAt  time.Time
}

// The two actions of a file's release: a version is put in force, in the place of the one that is; or the file is taken out of force.
const (
	Confirm = "confirm"
	Suspend = "suspend"
)

// FileEvent is one of them. Version is the one put in force, or the one that was.
type FileEvent struct {
	Revision int       `json:"revision"`
	Action   string    `json:"action"`
	Version  int       `json:"version"`
	At       time.Time `json:"at"`
}

// FileRelease is which version is in force, and how that came to be.
type FileRelease struct {
	Revision int         `json:"revision"`
	Current  int         `json:"current_version"`
	History  []FileEvent `json:"history"`
}

// FileStore keeps the files of every space under the isolation of the datasets: a call sees the rows of its space alone.
//
// SaveFile adds a version: the first of a new file when expected is 0 (ErrConflict when the id is taken, by a deleted file too; ErrBudget at
// MaxFiles), else the one after expected (ErrConflict when that is not the latest; ErrBudget at MaxFileVersions).
//
// File answers a version with its rows, the latest for 0; FileVersions all of a file's, the latest first, without their content.
//
// ReleaseFile puts a version in force or takes the file out of force, when expected is the revision the caller saw (ErrConflict otherwise). Who saved
// a version cannot confirm it (privatedocs.ErrApprovalRequired); an emptied one cannot be confirmed (ErrConflict).
//
// EmptyFileVersion removes the content of a version that is not in force (ErrConflict otherwise; ErrNotFound for one that has none). DeleteFile removes a file that is not in force (ErrConflict
// otherwise) from every answer, and the content of all its versions.
//
// CurrentFile is the version in force with its rows: ErrNotFound for a file that has none.
type FileStore interface {
	SaveFile(ctx context.Context, space r.Owner, saver, id, name string, expected int, c FileContent) (FileEntry, error)
	File(ctx context.Context, space r.Owner, id string, version int) (FileEntry, error)
	FileVersions(ctx context.Context, space r.Owner, id string) ([]FileEntry, error)
	Files(ctx context.Context, space r.Owner) ([]FileSummary, error)
	FileRelease(ctx context.Context, space r.Owner, id string) (FileRelease, error)
	ReleaseFile(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (FileRelease, error)
	EmptyFileVersion(ctx context.Context, space r.Owner, id string, version int) error
	DeleteFile(ctx context.Context, space r.Owner, id string) error
	CurrentFile(ctx context.Context, space r.Owner, id string) (FileEntry, error)
}

// Valid says whether a store may keep the content: named columns, each once, rows of their width, and every value in the raw form of its column.
func (c FileContent) Valid() bool {
	if len(c.Columns) == 0 || len(c.Columns) > MaxFileColumns || len(c.Rows) == 0 || len(c.Rows) > MaxFileRows {
		return false
	}
	seen := map[string]bool{}
	for _, k := range c.Columns {
		if !validSourceName(k.Name) || seen[k.Name] || !slices.Contains(fileFamilies, k.Family) || !validLine(k.Type, MaxSourceNameBytes) || k.Comment != "" {
			return false
		}
		seen[k.Name] = true
	}
	for _, row := range c.Rows {
		if len(row) != len(c.Columns) {
			return false
		}
		for i, v := range row {
			if v == nil {
				if !c.Columns[i].Nullable {
					return false
				}
				continue
			}
			if text, ok := Raw(c.Columns[i].Family, *v); !ok || text != *v {
				return false
			}
			if _, code := fit(Column{Type: "string"}, v); code != "" {
				return false
			}
		}
	}
	b, e := json.Marshal(c)
	return e == nil && len(b) <= MaxFileBytes
}

var fileFamilies = []Family{FamilyString, FamilyInteger, FamilyDecimal, FamilyDate, FamilyTime, FamilyInstant, FamilyBoolean}

// CheckFileSave is what every store holds a save to before it looks for the file.
func CheckFileSave(space r.Owner, saver, id, name string, expected int, c FileContent) error {
	if !validSpace(space) || saver == "" {
		return r.ErrDenied
	}
	if expected < 0 || !ValidID(id) || !validLine(name, MaxNameBytes) || !c.Valid() {
		return r.ErrInvalid
	}
	return nil
}

// CheckFileRelease holds a release to the state of the file, and answers the version in force after it.
func CheckFileRelease(approver, action string, version, expected, revision, latest, current int, entry func(version int) (FileEntry, error)) (int, error) {
	if approver == "" {
		return 0, r.ErrDenied
	}
	if version < 1 || version > latest || expected < 0 || action != Confirm && action != Suspend {
		return 0, r.ErrInvalid
	}
	if expected != revision || (version == current) != (action == Suspend) {
		return 0, r.ErrConflict
	}
	if revision >= MaxFileReleases {
		return 0, r.ErrBudget
	}
	if action == Suspend {
		return 0, nil
	}
	v, e := entry(version)
	switch {
	case e != nil:
		return 0, e
	case v.Emptied:
		return 0, r.ErrConflict
	case v.SavedBy == "" || v.SavedBy == approver:
		return 0, privatedocs.ErrApprovalRequired
	}
	return version, nil
}

// ReplayFileEvents is the version a history leaves in force, 0 for none; false when it is not a history a store wrote.
func ReplayFileEvents(history []FileEvent) (int, bool) {
	current := 0
	for i, h := range history {
		if h.Revision != i+1 || h.Version < 1 || (h.Version == current) != (h.Action == Suspend) || h.Action != Confirm && h.Action != Suspend {
			return 0, false
		}
		current = 0
		if h.Action == Confirm {
			current = h.Version
		}
	}
	return current, true
}

// Shelf is a product's files in the platform's store.
type Shelf struct {
	Store FileStore
	Space r.Owner // reporting.TeamOf the tenant, and the product
}

// Filed is a backend whose relations are the files of a shelf, which it is given with the platform: it has nothing of its own to ask.
type Filed interface {
	UseShelf(Shelf) error
}

// Files says whether the connection's relations are files that people keep in the platform.
func (s *Source) Files() bool {
	_, ok := s.backend.(Filed)
	return ok
}

// Keeper says whether the person may see and change the rows of the product's files: only who may read everything of it, because a table is given,
// looked at and put in force whole, whoever's its rows are. ErrDenied for everybody else.
func (s *Source) Keeper(ctx context.Context, sc r.SourceContext) error {
	_, rights, e := s.authority(ctx, sc)
	if e != nil {
		return e
	}
	if !s.Files() || !rights.All {
		return r.ErrDenied
	}
	return nil
}

// FileProblem is what is wrong between a published dataset and a version that would be put under it.
type FileProblem struct {
	Dataset string  `json:"dataset"`
	Version string  `json:"version"`
	Problem Problem `json:"problem"`
}

// UsedBy lists the published datasets over a file.
func (s *Source) UsedBy(ctx context.Context, sc r.SourceContext, id string) ([]Published, error) {
	p, _, e := s.authority(ctx, sc)
	if e != nil {
		return nil, e
	}
	list, e := s.published(ctx, p, sc)
	if e != nil {
		return nil, e
	}
	return slices.DeleteFunc(slices.Clone(list), func(v Published) bool { return v.Definition.Relation != FileRelation(id) }), nil
}

// FileRelation is how a definition names a file.
func FileRelation(id string) Relation { return Relation{Query: id} }

// FitContent holds published datasets to a content before it is put under them: the columns they read, and every value of them, whatever day and whoever's it
// is, so that a table that would stop a report is refused when somebody is there to mend it.
func FitContent(list []Published, c FileContent) []FileProblem {
	var out []FileProblem
	for _, v := range list {
		d := v.Definition
		problems := FitTypes(d, c.Columns)
		if len(problems) == 0 {
			d.AsOf = nil // every day
			got, e := Select(Plan{Definition: d, Limit: len(c.Rows) + 1}, Table{Columns: c.Columns, Rows: c.Rows})
			problem := &Problem{Path: "relation", Code: CodeStatement}
			switch {
			case e != nil:
			case got.Misfit != "":
				problem = &Problem{Column: got.Misfit, Code: CodeValueMisfit}
			default:
				_, problem = cells(d, Plan{Definition: d}, got)
			}
			if problem != nil {
				problems = append(problems, *problem)
			}
		}
		for _, p := range problems {
			out = append(out, FileProblem{Dataset: d.ID, Version: v.Version, Problem: d.located(p)})
		}
	}
	return out
}

// FilesEngine is the engine of a connection whose tables people give the platform themselves.
const FilesEngine = "files"

// files: such a connection has nothing to be reached at. Its datasets may still be the operator's, and a file may hold the companies' names.
func (o Options) files(func(string) string) (Access, error) {
	own := Options{Engine: o.Engine, DatasetsFile: o.DatasetsFile, Companies: o.Companies}
	if !reflect.DeepEqual(o, own) {
		return Access{}, errConfig("options", "of files are engine, datasets_file and companies, and no others")
	}
	return Access{}, nil
}
