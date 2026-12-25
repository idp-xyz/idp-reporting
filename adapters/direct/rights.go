package direct

import (
	"slices"

	r "idp.local/reporting/reporting"
)

// Everything is the company a person asks for who wants every row: those whose scope has no value, and those of a dataset without a scope
// column, are in no other answer. Only a person who may read everything may ask for it (ADR 0032 decision 5).
const Everything = "*"

// EverythingName is how the company directory calls it.
const EverythingName = "全部"

// Rights are the companies the operator lets a person read of one direct product: a list, or everything.
type Rights struct {
	All       bool
	Companies []string
}

// covers says whether the rights reach the companies of a query on the dataset.
func (v Rights) covers(d Definition, companies []string) bool {
	if len(companies) == 0 {
		return false
	}
	for _, c := range companies {
		if !v.All && (c == Everything || !slices.Contains(v.Companies, c)) {
			return false
		}
	}
	// A dataset that does not say whose a row is has rows for nobody in particular.
	return d.Scope != "" || v.All
}

// everything says whether the query asks for every row, alone or not at all.
func everything(companies []string) (bool, error) {
	if !slices.Contains(companies, Everything) {
		return false, nil
	}
	if len(companies) != 1 {
		return false, r.ErrInvalid
	}
	return true, nil
}
