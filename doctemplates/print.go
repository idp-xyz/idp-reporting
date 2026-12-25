package doctemplates

import (
	"fmt"

	r "idp.local/reporting/reporting"
)

// Prints (S32-A, docs/ADR_0034_DAILY_PRINTING.md): the documents that a run is under a template, without a number.

// BoundDocument is one document bound from the rows of its group (BindGroup), ready to be laid out.
type BoundDocument struct {
	Values map[string]string
	Table  *TableData
}

// Printable refuses a template that is not printed: one that shows the issue number, which a print has none of, and one of schema 1.x, whose
// document is a row beside the table of all rows and so not one of a stack.
func Printable(d Document) error {
	if !d.Banded() {
		return fmt.Errorf("doctemplates: a template of schema 1.x is not printed: %w", r.ErrUnsupported)
	}
	for _, bi := range d.Items() {
		if bi.Item.Source == SourceIssueNumber {
			return Refuse(r.ErrUnsupported, Detail{Reason: ReasonIssueNumber, Band: bi.Band, Element: bi.Item.ID})
		}
	}
	return nil
}

// Documents are the documents that the snapshot is under the template, in the order of its rows: the groups that have rows. The place of a
// document in the answer is what a print names it by.
func Documents(d Document, s r.Snapshot) ([]RowGroup, error) {
	groups, e := Groups(d, s)
	if e != nil {
		return nil, e
	}
	out := groups[:0:0]
	for _, g := range groups {
		if len(g.Rows) > 0 {
			out = append(out, g)
		}
	}
	return out, nil
}

// BindDocument binds one of them. A document has at most as many rows as a small result.
func BindDocument(d Document, s r.Snapshot, g RowGroup) (BoundDocument, error) {
	if len(g.Rows) > r.MaxRows {
		return BoundDocument{}, r.ErrTooLarge
	}
	values, table, e := BindGroup(d, s, g)
	return BoundDocument{Values: values, Table: table}, e
}
