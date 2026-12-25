package direct

import (
	"context"
	"errors"
	"fmt"
	"time"

	r "idp.local/reporting/reporting"
)

// Family is what kind of values a source's column holds, whatever the database calls the type.
type Family string

// The families. A family the platform does not take (a binary float, whose sums depend on their order; a document, an interval, bytes) is
// FamilyOther: a view that casts it says what is meant.
const (
	FamilyString  Family = "string"
	FamilyInteger Family = "integer"
	FamilyDecimal Family = "decimal"
	FamilyDate    Family = "date"
	FamilyTime    Family = "time"    // a date and a time without a zone
	FamilyInstant Family = "instant" // a date and a time that say which instant they are
	FamilyBoolean Family = "boolean"
	FamilyOther   Family = "other"
)

// takes says whether a column of the dataset's type can be filled from a source's column of the family. An integer or a decimal may be read
// as a text (a number that names something), an integer as a decimal and the other way round; whether each value fits is judged value by
// value. A time is never read as a date: which day it falls on is a question about a timezone, which a view answers.
func (f Family) takes(typ string) bool {
	switch typ {
	case "string":
		return f == FamilyString || f == FamilyInteger || f == FamilyDecimal
	case "integer", "decimal":
		return f == FamilyInteger || f == FamilyDecimal
	case "date":
		return f == FamilyDate
	case "datetime":
		return f == FamilyTime || f == FamilyInstant
	case "boolean":
		return f == FamilyBoolean
	}
	return false
}

// SourceColumn is one column of a relation as the source's own catalogue has it.
type SourceColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // the source's word for the type
	Family   Family `json:"family"`
	Nullable bool   `json:"nullable"` // whether the source may hold no value; true when it cannot tell
	Comment  string `json:"comment,omitempty"`
}

// SourceRelation is a relation the account may read.
type SourceRelation struct {
	Relation
	Kind    string `json:"kind"` // table, view, query, request of an api, or file
	Comment string `json:"comment,omitempty"`
	// AsOf is the business date a dataset over the relation must have: of an API's request that is asked for a day.
	AsOf *RequestDate `json:"as_of,omitempty"`
}

// RequestDate is the column a request is narrowed by. Match is `on` when the API answers the rows of the one day and no others can be made of
// it, and empty when the dataset may have either.
type RequestDate struct {
	Column string `json:"column"`
	Match  string `json:"match,omitempty"`
}

// The errors of a backend. ErrUnavailable of the core is a database that cannot be asked now; every other failure of a read is about the
// definition or the data.
var (
	// ErrWritable: the account can do more than read.
	ErrWritable = errors.New("the account of the direct source can write")
	// ErrRelation: the relation, or a column of it, is not there or not readable any more.
	ErrRelation = errors.New("the relation of the dataset cannot be read")
	// ErrTooSlow: the statement ran out of its time.
	ErrTooSlow = errors.New("the statement ran out of its time")
	// ErrTooLarge: the rows are more bytes than a result of the platform may be.
	ErrTooLarge = errors.New("the rows are larger than a result may be")
	// ErrStatement: the database could not finish the statement because of the data or of what the relation does with it (a division by
	// zero in a view, a cast that fails).
	ErrStatement = errors.New("the database could not finish the statement")
)

// ErrRefused is an API that does not take the key. To a reader it is a source that cannot be asked now.
var ErrRefused = fmt.Errorf("the source refused the key: %w", r.ErrUnavailable)

// AccountError is an account that can do more than read: what it can do, and to what, in names of the source's own catalogue.
type AccountError struct{ Why string }

func (e *AccountError) Error() string { return ErrWritable.Error() + ": " + e.Why }
func (e *AccountError) Unwrap() error { return ErrWritable }

// Backend reads one database. It writes the statement of a Plan, runs it in a transaction that can only read, and answers texts: the
// source's exact values in the raw forms fit.go reads. It never rounds, converts through a float, orders or adds up.
type Backend interface {
	// Check asks the database whether the account can only read: ErrWritable when it can do more, reporting.ErrUnavailable when the
	// database cannot be asked. Open connections are held to the same rule.
	Check(ctx context.Context) error
	// Describe is the relation's columns as the source has them now, in the source's order; with names, those columns and no other.
	Describe(ctx context.Context, rel Relation, names []string) ([]SourceColumn, error)
	// Relations lists the tables and views of the allowed schemas the account may read, and the operator's queries, by name.
	Relations(ctx context.Context) ([]SourceRelation, error)
	// Read runs the plan: at most p.Limit rows of len(p.Columns) texts, nil for no value, and the database's time of the read.
	Read(ctx context.Context, p Plan) (Rows, error)
	Close()
}

// Plan is a read as the engine asks a backend for it: the definition, what the query narrows it by, and how many rows are wanted at most.
type Plan struct {
	Definition Definition
	// Scopes are the values the scope column must have one of; nil reads every row, which is only planned for a person who may.
	Scopes []string
	// AsOf is the query's date, when the definition has a business date; From and To are the first instants of that day and of the next.
	AsOf     string
	From, To time.Time
	Filters  []r.Filter
	Limit    int
	// Bytes is how many bytes the texts of the rows may have in all: with one more the read is ErrTooLarge.
	Bytes int
}

// Rows is what a backend read. Scopes holds each row's scope as the source has it, for a dataset of single rows that has a scope column, so
// that the engine holds every row to the query itself; nil when the rows are groups. Misfit names a grouped metric of which a source
// value was absent or did not fit the declared scale, which its sum would not show. Mark is what the source itself calls the state that was read,
// when it has a name for it; the evidence says that then, and the moment of the read otherwise.
type Rows struct {
	Rows   [][]*string
	Scopes []*string
	Misfit string
	Mark   string
	At     time.Time
}
