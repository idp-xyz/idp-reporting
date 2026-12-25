package labels

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// What this platform writes. PHI refuses any other version, and so does Convert when PHI says it speaks another.
const (
	SourceFormat    = "phi-node-ir"
	CompilerVersion = "phi-node-ir/v1"
	unit            = "0.01mm"

	maxCapabilitiesBytes = 256 << 10
	// MaxSourceBytes is the largest converted label, images included. PHI takes a request of 16 MiB, in which the source is a JSON string.
	MaxSourceBytes = 12 << 20
)

// Capabilities is PHI's answer to "what do you print" (GET /v1/label-capabilities), as far as a label template depends on it. The
// symbologies are read from here and kept nowhere else (ADR 0035 decision 5).
type Capabilities struct {
	SourceFormat    string      `json:"source_format"`
	CompilerVersion string      `json:"compiler_version"`
	Unit            string      `json:"unit"`
	DPI             []int       `json:"dpi"`
	Rotations       []int       `json:"rotations"`
	OutputFormats   []string    `json:"output_formats"`
	MaxImageBytes   int         `json:"max_image_bytes"`
	NodeTypes       []NodeType  `json:"node_types"`
	Symbologies     []Symbology `json:"symbologies"`
}

// NodeType is a kind of element PHI prints, and the printer languages that can express it.
type NodeType struct {
	Type          string   `json:"type"`
	OutputFormats []string `json:"output_formats"`
}

// Symbology is a bar code PHI prints. Data says in words what it can hold.
type Symbology struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Data          string   `json:"data"`
	OutputFormats []string `json:"output_formats"`
}

// DecodeCapabilities reads PHI's answer. PHI may say more than this platform knows, so unknown keys are passed over.
func DecodeCapabilities(data []byte) (Capabilities, error) {
	var c Capabilities
	if len(data) > maxCapabilitiesBytes {
		return c, r.ErrBudget
	}
	if json.Unmarshal(data, &c) != nil {
		return c, r.ErrInvalid
	}
	if c.SourceFormat != SourceFormat || c.CompilerVersion != CompilerVersion || c.Unit != unit || len(c.OutputFormats) == 0 {
		return c, unsupported(Detail{Reason: ReasonIncompatible})
	}
	return c, nil
}

// everywhere says whether formats holds every printer language PHI has. A template does not say what it will be printed on, so a label that
// one kind of printer cannot print would pass here and be refused on the floor.
func (c Capabilities) everywhere(formats []string) bool {
	return !slices.ContainsFunc(c.OutputFormats, func(f string) bool { return !slices.Contains(formats, f) })
}

func (c Capabilities) printsNode(name string) bool {
	return slices.ContainsFunc(c.NodeTypes, func(n NodeType) bool { return n.Type == name && c.everywhere(n.OutputFormats) })
}

// Offers is what a designer may choose from for an element of this type.
func (c Capabilities) Offers(elementType string) []Symbology {
	kind := map[string]string{ElementBarcode: "linear", ElementMatrix: "matrix"}[elementType]
	out := []Symbology{}
	for _, s := range c.Symbologies {
		if s.Kind == kind && c.everywhere(s.OutputFormats) {
			out = append(out, s)
		}
	}
	return out
}

// Publication is what PHI is sent for one version of a label: what it draws, and what it asks of the values. The name, the template's id
// and the number of the version belong to whoever sends it.
type Publication struct {
	Source          string          // the phi-node-ir document, byte for byte what Checksum covers
	Checksum        string          // "sha256:" and the digest of Source
	CompilerVersion string          // CompilerVersion
	Schema          json.RawMessage // JSON Schema of the values
}

// ImageSource gives the bytes of an image a template names.
type ImageSource func(doctemplates.ImageRef) ([]byte, error)

type document struct {
	RootNodes []node `json:"root_nodes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	DPI       int    `json:"dpi"`
}

type node struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	X        int        `json:"x"`
	Y        int        `json:"y"`
	W        int        `json:"w"`
	H        int        `json:"h"`
	Rotation int        `json:"rotation,omitempty"`
	Content  string     `json:"content,omitempty"`
	Style    *style     `json:"style,omitempty"`
	Binding  *binding   `json:"binding,omitempty"`
	When     *Condition `json:"visibility_condition,omitempty"`
	Children []node     `json:"children,omitempty"`
}

type style struct {
	FontSize    int         `json:"fontSize,omitempty"`
	FontWeight  string      `json:"fontWeight,omitempty"`
	TextAlign   string      `json:"textAlign,omitempty"`
	Symbology   string      `json:"symbology,omitempty"`
	ECCLevel    string      `json:"ecc_level,omitempty"`
	IncludeText *bool       `json:"include_text,omitempty"`
	BorderWidth json.Number `json:"borderWidth,omitempty"`
}

type binding struct {
	Path     string `json:"path"`
	Required bool   `json:"required,omitempty"`
}

// Convert turns a template into what PHI is sent. The same template, images and version of the format always give the same bytes, so that
// sending a version again is recognised as the same.
//
// What PHI would not print as designed is refused, naming the element, and nothing is replaced by something similar. PHI checks again when
// it gets the label, and knows more: whether a fixed code is valid for its symbology and whether it fits its box.
func Convert(t Template, c Capabilities, images ImageSource) (Publication, error) {
	if e := Validate(t); e != nil {
		return Publication{}, e
	}
	if !slices.Contains(c.DPI, t.DPI) {
		return Publication{}, unsupported(Detail{Reason: ReasonNotPrinted})
	}
	optional := map[string]bool{}
	for _, f := range t.Fields {
		optional[f.Name] = !f.Required
	}
	doc := document{RootNodes: []node{}, Width: int(t.Width) * 10, Height: int(t.Height) * 10, DPI: t.DPI}
	for _, el := range t.Elements {
		n, e := convertElement(t, el, c, optional, images)
		if e != nil {
			return Publication{}, e
		}
		doc.RootNodes = append(doc.RootNodes, n)
	}
	source, e := marshal(doc)
	if e != nil {
		return Publication{}, e
	}
	if len(source) > MaxSourceBytes {
		return Publication{}, r.ErrBudget
	}
	schema, e := parameterSchema(t.Fields)
	if e != nil {
		return Publication{}, e
	}
	return Publication{Source: string(source), Checksum: checksum(source), CompilerVersion: CompilerVersion, Schema: schema}, nil
}

func checksum(source []byte) string {
	sum := sha256.Sum256(source)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func convertElement(t Template, el Element, c Capabilities, optional map[string]bool, images ImageSource) (node, error) {
	not := func(reason string) (node, error) { return node{}, unsupported(Detail{Reason: reason, Element: el.ID}) }
	n := node{ID: el.ID, Type: el.Type, X: int(el.X) * 10, Y: int(el.Y) * 10, W: int(el.Width) * 10, H: int(el.Height) * 10,
		Rotation: el.Rotation, Content: el.Text, When: el.When}
	if el.Field != "" {
		n.Binding = &binding{Path: el.Field, Required: !optional[el.Field]}
	}
	switch el.Type {
	case ElementText:
		n.Style = &style{FontSize: el.FontSize, TextAlign: el.Align}
		if el.Bold {
			n.Style.FontWeight = "bold"
		}
	case ElementBarcode, ElementMatrix:
		if !slices.ContainsFunc(c.Offers(el.Type), func(s Symbology) bool { return s.ID == el.Symbology }) {
			return not(ReasonNotPrinted)
		}
		n.Style = &style{TextAlign: el.Align, Symbology: el.Symbology, ECCLevel: el.ECC}
		if el.Type == ElementMatrix {
			n.Type = "qr"
		} else {
			n.Style.IncludeText = &el.HumanReadable
		}
	case ElementImage:
		if images == nil {
			return not(ReasonImage)
		}
		data, e := images(*el.Image)
		if errors.Is(e, r.ErrNotFound) {
			return not(ReasonImage)
		}
		if e != nil {
			return node{}, e
		}
		sum := sha256.Sum256(data)
		format, _, _, e := doctemplates.ImageInfo(data)
		if e != nil || hex.EncodeToString(sum[:]) != el.Image.SHA256 || len(data) > c.MaxImageBytes {
			return not(ReasonImage)
		}
		n.Content = "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data)
	case ElementRect:
		n.Style = &style{BorderWidth: el.Border.points()}
	}
	if !c.printsNode(n.Type) || !slices.Contains(c.Rotations, el.Rotation) {
		return not(ReasonNotPrinted)
	}

	// An optional value that is missing prints nothing as a text. As a bar code it would have PHI refuse the whole print, because a bar code
	// of nothing is none: the code is left out instead. An element has one condition, so that a code that already has one is put into a
	// group, and the group carries this one.
	if (el.Type == ElementBarcode || el.Type == ElementMatrix) && optional[el.Field] {
		present := &Condition{Field: el.Field, Operator: OpNotEmpty}
		switch {
		case n.When == nil:
			n.When = present
		case *n.When != *present:
			if !c.printsNode("group") {
				return not(ReasonNotPrinted)
			}
			n = node{ID: el.ID + "-present", Type: "group", W: int(t.Width) * 10, H: int(t.Height) * 10, When: present, Children: []node{n}}
		}
	}
	return n, nil
}
