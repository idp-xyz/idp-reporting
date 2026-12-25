package direct

import (
	"bytes"
	"context"
	"fmt"
	"io"

	r "idp.local/reporting/reporting"
)

// Published is one published version of a dataset.
type Published struct {
	Version    string
	Definition Definition
}

// Ref is the dataset version's reference in a query.
func (p Published) Ref() r.Ref { return r.Ref{ID: p.Definition.ID, Version: p.Version} }

// Datasets answers the published dataset versions of one connection: those of the file beside the configuration, or the platform's own.
type Datasets interface {
	Published(ctx context.Context, tenant, integration string) ([]Published, error)
}

// The bounds of a connection's datasets.
const (
	MaxDatasets          = 100 // as for every source
	MaxDatasetsFileBytes = 1 << 20
)

// file is the datasets of a connection whose operator keeps them beside the configuration (`datasets_file`).
type file struct {
	SchemaVersion string        `json:"schema_version"`
	Datasets      []fileDataset `json:"datasets"`
}

type fileDataset struct {
	Version    string     `json:"version"`
	Definition Definition `json:"definition"`
}

// DatasetsFile reads the datasets of a connection from a file's bytes: every one well formed, no version twice. The error names the
// dataset and the field, never a value.
func DatasetsFile(in io.Reader) ([]Published, error) {
	raw, err := io.ReadAll(io.LimitReader(in, MaxDatasetsFileBytes+1))
	if err != nil || len(raw) > MaxDatasetsFileBytes {
		return nil, errConfig("datasets_file", fmt.Sprintf("must be readable and at most %d bytes", MaxDatasetsFileBytes))
	}
	var f file
	if r.DecodeStrict(bytes.NewReader(raw), &f) != nil {
		return nil, errConfig("datasets_file", "must be one JSON object of the documented fields, without null or a repeated key")
	}
	if f.SchemaVersion != "1.0" || len(f.Datasets) == 0 || len(f.Datasets) > MaxDatasets {
		return nil, errConfig("datasets_file", fmt.Sprintf("must say schema_version 1.0 and hold 1 to %d datasets", MaxDatasets))
	}
	seen := map[r.Ref]bool{}
	out := make([]Published, 0, len(f.Datasets))
	for i, d := range f.Datasets {
		p := Published{Version: d.Version, Definition: d.Definition}
		if !ValidID(d.Version) || seen[p.Ref()] {
			return nil, errConfig(fmt.Sprintf("datasets_file: datasets[%d].version", i), "must be 1 to 64 letters, digits, dots, underscores or hyphens, and a dataset's version stands once")
		}
		seen[p.Ref()] = true
		if problems := d.Definition.Check(); len(problems) > 0 {
			return nil, errConfig(fmt.Sprintf("datasets_file: datasets[%d].definition.%s", i, problems[0].Path), "is refused: "+problems[0].Code)
		}
		out = append(out, p)
	}
	return out, nil
}

// fixed are the datasets of a file: the same for as long as the server runs.
type fixed []Published

func (f fixed) Published(context.Context, string, string) ([]Published, error) { return f, nil }
