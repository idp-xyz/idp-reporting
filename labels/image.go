package labels

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// MaxImages is the most images a tenant keeps for its labels; a deleted one is not counted.
const MaxImages = 200

// Image is a picture on labels (L3, docs/L3_SCOPE.md): a logo, a handling mark. It is the tenant's, as the labels are, and never changes: a
// label names it by its id and the digest of its bytes (Element.Image), and what PHI is sent holds the bytes themselves.
type Image struct {
	ID      string
	SHA256  string
	Format  string // doctemplates.FormatPNG or FormatJPEG
	Width   int    // pixels
	Height  int
	SavedAt time.Time
}

// CheckImage is what every store holds an upload to. It answers the bytes that are kept, by the rules of the images of documents: read and
// written again, without what a camera or a drawing program put beside the picture.
func CheckImage(team r.Identity, data []byte) (Image, []byte, error) {
	if e := CheckSpace(team); e != nil {
		return Image{}, nil, e
	}
	kept, format, width, height, e := doctemplates.NormalizeImage(data)
	if e != nil {
		return Image{}, nil, e
	}
	return Image{SHA256: digestOf(kept), Format: format, Width: width, Height: height}, kept, nil
}

// CheckKeptImage holds what a store read to what was kept.
func CheckKeptImage(v Image, data []byte) error {
	if digestOf(data) != v.SHA256 {
		return r.ErrIntegrity
	}
	return nil
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CheckImages refuses a version that names an image the tenant does not have, naming the element. have is asked in the step that saves the
// version, so that an image is not deleted under it.
func CheckImages(t Template, have func(doctemplates.ImageRef) (bool, error)) error {
	for _, el := range t.Elements {
		if el.Image == nil {
			continue
		}
		ok, e := have(*el.Image)
		if e != nil {
			return e
		}
		if !ok {
			return unsupported(Detail{Reason: ReasonImage, Element: el.ID})
		}
	}
	return nil
}
