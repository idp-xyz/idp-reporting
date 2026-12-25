package direct

import (
	"context"
	"slices"
	"strings"

	r "idp.local/reporting/reporting"
)

// DirectoryOptions names where the companies' names are: a relation, and its two columns. Without it a company is listed by its id.
type DirectoryOptions struct {
	Relation Relation `json:"relation"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
}

func (o DirectoryOptions) definition() Definition {
	return Definition{ID: "companies", Name: "companies", Relation: o.Relation, Timezone: "UTC", Columns: []Column{
		{ID: "id", Label: "id", Role: RoleDimension, Type: "string", Source: o.ID},
		{ID: "name", Label: "name", Role: RoleDimension, Type: "string", Source: o.Name, Nullable: true},
	}}
}

// ListCompanies lists what the person may ask for: the companies of their binding, or, for who may read everything, everything as one choice
// and the source's companies after it. The list is not whole when the source has more, or has none to list: an id can then be typed. The
// names are the source's; a company without one is listed by its id, and so is every company when the names cannot be read, because
// what a person may read does not depend on them.
func (s *Source) ListCompanies(ctx context.Context, sc r.SourceContext) (r.CompanyList, error) {
	_, rights, e := s.authority(ctx, sc)
	if e != nil {
		return r.CompanyList{}, e
	}
	names, whole := map[string]string{}, false
	if s.directory != nil {
		names, whole = s.names(ctx, rights)
	}
	out := r.CompanyList{Companies: []r.Company{}}
	add := func(id string) {
		if len(out.Companies) == r.MaxCompanies {
			out.Partial = true
			return
		}
		name := names[id]
		if name == "" {
			name = id
		}
		out.Companies = append(out.Companies, r.Company{ID: id, Name: name})
	}
	if !rights.All {
		for _, id := range rights.Companies {
			add(id)
		}
		return out, nil
	}
	names[Everything] = EverythingName
	add(Everything)
	ids := make([]string, 0, len(names))
	for id := range names {
		if id != Everything {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int { return strings.Compare(a, b) })
	for _, id := range ids {
		add(id)
	}
	out.Partial = out.Partial || !whole
	return out, nil
}

// names reads the companies' names, of the person's own companies when they have a list, and says whether that was all of them.
func (s *Source) names(ctx context.Context, rights Rights) (map[string]string, bool) {
	out := map[string]string{}
	d := s.directory.definition()
	plan := Plan{Definition: d, Limit: r.MaxCompanies, Bytes: r.MaxResultBytes}
	if !rights.All {
		plan.Definition.Scope, plan.Scopes = s.directory.ID, rights.Companies
	}
	got, e := s.backend.Read(ctx, plan)
	if e != nil {
		return out, false
	}
	whole := len(got.Rows) < plan.Limit
	for _, row := range got.Rows {
		if len(row) != 2 || row[0] == nil || *row[0] == Everything || !validLine(*row[0], r.MaxCompanyBytes) {
			whole = false
			continue
		}
		name := ""
		if row[1] != nil && validLine(*row[1], r.MaxCompanyBytes) {
			name = strings.TrimSpace(*row[1])
		}
		if out[*row[0]] == "" {
			out[*row[0]] = name
		}
	}
	return out, whole
}
