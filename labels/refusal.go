package labels

import (
	"errors"
	"fmt"

	r "idp.local/reporting/reporting"
)

// The reasons a label template is refused. Like the reasons of doctemplates they travel to the client with the place they apply to: names,
// never values.
const (
	// ReasonShape: a setting is missing, out of its range, or one an element of this type does not have.
	ReasonShape = "SHAPE"
	// ReasonDuplicate: a field name or an element id is taken twice.
	ReasonDuplicate = "DUPLICATE"
	// ReasonFieldName: a field name is not a letter followed by at most 39 letters, digits and underscores.
	ReasonFieldName = "FIELD_NAME"
	// ReasonLength: the length bound of a field is missing or out of its range.
	ReasonLength = "LENGTH"
	// ReasonSample: the sample is no value the field would accept.
	ReasonSample = "SAMPLE"
	// ReasonRotation: a rotation other than 0, 90, 180 or 270 degrees.
	ReasonRotation = "ROTATION"
	// ReasonOutside: the element, as it is turned, does not lie on the label.
	ReasonOutside = "OUTSIDE"
	// ReasonContent: an element has no content, or two, or one that cannot be printed.
	ReasonContent = "CONTENT"
	// ReasonPlaceholder: a fixed text holds {{, which PHI prints as it stands; the value of a field is an element of its own.
	ReasonPlaceholder = "PLACEHOLDER"
	// ReasonUnknownField: an element or its condition names a field the template does not declare.
	ReasonUnknownField = "UNKNOWN_FIELD"
	// ReasonCondition: the field cannot be compared like this, or never has this value.
	ReasonCondition = "CONDITION"
	// ReasonDoesNotFit: a text is taller than its box.
	ReasonDoesNotFit = "DOES_NOT_FIT"
	// ReasonName: a label that is kept has no name.
	ReasonName = "NAME"

	// ReasonIncompatible: PHI speaks another version of the format than this platform.
	ReasonIncompatible = "PHI_INCOMPATIBLE"
	// ReasonNotPrinted: PHI does not print the resolution, the element type, the rotation or the symbology, or not on every kind of printer.
	ReasonNotPrinted = "NOT_PRINTED"
	// ReasonImage: the image is not there any more, is not the one the template names, or is larger than PHI takes.
	ReasonImage = "IMAGE"
	// ReasonNoPHI: the tenant has no PHI in this deployment, and so nobody to print a label.
	ReasonNoPHI = "NO_PHI"

	// ReasonValue: a print has no value for a required field, or one the field does not take.
	ReasonValue = "VALUE"
	// ReasonNoSites: the operator named no site at which the tenant may print.
	ReasonNoSites = "NO_SITES"
	// ReasonPrinter: the printer is not there any more, or not at a site of the tenant's.
	ReasonPrinter = "PRINTER"
	// ReasonLanguage: PHI does not know what the printer speaks, and the print does not say it.
	ReasonLanguage = "LANGUAGE"
)

// Detail says why and where a template was refused.
type Detail struct {
	Reason  string `json:"reason"`
	Element string `json:"element,omitempty"`
	Field   string `json:"field,omitempty"`
}

// Refusal is a refusal with its detail. It wraps ErrInvalid for a template that is none and ErrUnsupported for one PHI does not print.
type Refusal struct {
	Detail Detail
	err    error
}

func (e *Refusal) Unwrap() error { return e.err }

func (e *Refusal) Error() string {
	s := e.Detail.Reason
	if e.Detail.Element != "" {
		s += " element " + e.Detail.Element
	}
	if e.Detail.Field != "" {
		s += " field " + e.Detail.Field
	}
	return fmt.Sprintf("%s: %v", s, e.err)
}

func refuse(d Detail) error      { return &Refusal{Detail: d, err: r.ErrInvalid} }
func unsupported(d Detail) error { return &Refusal{Detail: d, err: r.ErrUnsupported} }

// DetailOf returns the detail of the first refusal in err's chain.
func DetailOf(err error) (Detail, bool) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Detail, true
	}
	return Detail{}, false
}
