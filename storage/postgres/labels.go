package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/internal/fixturedb"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The labels and their images (L2, migration 025, docs/L2_SCOPE.md; L3, migration 026; L4, docs/L4_SCOPE.md). A person's call runs in the
// context of the tenant's shared space and carries its predicate. A creation and a publication take the space's advisory lock, so that two of
// them count one after the other; a change locks the label's row and then what was published of it. Every time is the database's clock.
//
// label_messages holds what was published of each version. Until L4 it was also the list of what PHI was still to be told, and a server of
// that time may run beside this one while an upgrade rolls: a row is therefore written as one that is done, so that such a server leaves it
// alone, and a withdrawal moves its generation on, so that the answer to what is being sent just then changes nothing. The columns that only
// the sending needed (code, reason, attempts, reached, check_at, lease_until) are not read any more.

// labelSpace is the predicate of a space ($1..$3).
const labelSpace = "p.tenant=$1 AND p.issuer=$2 AND p.subject=$3"

// labelStanding are the columns a standing is read by.
const labelStanding = "m.version,m.action,m.checksum,m.asked_at,m.state='refused'"

// labelMessageKey names what was published of one version ($1..$5).
const labelMessageKey = "tenant=$1 AND issuer=$2 AND subject=$3 AND label_id=$4 AND version=$5"

var (
	labelRowSQL     = "SELECT p.latest,p.revision FROM reporting_s01.labels p WHERE " + labelSpace + " AND p.id=$4 AND p.state='active'"
	labelInsertSQL  = "INSERT INTO reporting_s01.labels(tenant,issuer,subject,id,latest) VALUES($1,$2,$3,$4,1)"
	labelsKeptSQL   = "SELECT count(*) FROM reporting_s01.labels p WHERE " + labelSpace + " AND p.state='active'"
	labelLatestSQL  = "UPDATE reporting_s01.labels p SET latest=$5,updated_at=clock_timestamp() WHERE " + labelSpace + " AND p.id=$4"
	labelVersionSQL = `INSERT INTO reporting_s01.label_versions(tenant,issuer,subject,label_id,version,name,data,data_sha256,saved_by)
VALUES($1,$2,$3,$4,$5,$6,$7,` + fmt.Sprintf(digestOf, "$7") + `,$8) RETURNING saved_at`
	labelEntrySQL = `SELECT v.version,v.name,v.data::text,v.data_sha256,v.saved_by,v.saved_at
FROM reporting_s01.labels p JOIN reporting_s01.label_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.label_id=p.id
WHERE ` + labelSpace + " AND p.id=$4 AND p.state='active' AND v.version=CASE $5::int WHEN 0 THEN p.latest ELSE $5::int END"
	// One statement, so that a listing never shows a label and its publications of two moments.
	labelListingSQL = `SELECT p.id,v.name,p.latest,p.revision,v.saved_at,m.version IS NOT NULL,coalesce(m.version,0),coalesce(m.action,''),coalesce(m.checksum,''),coalesce(m.asked_at,v.saved_at),coalesce(m.state,'')='refused'
FROM reporting_s01.labels p
JOIN reporting_s01.label_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.label_id=p.id AND v.version=p.latest
LEFT JOIN reporting_s01.label_messages m ON m.tenant=p.tenant AND m.issuer=p.issuer AND m.subject=p.subject AND m.label_id=p.id
WHERE ` + labelSpace + ` AND p.state='active' ORDER BY p.id COLLATE "C",m.version`
	labelStandingsSQL = "SELECT " + labelStanding + " FROM reporting_s01.label_messages m WHERE m.tenant=$1 AND m.issuer=$2 AND m.subject=$3 AND m.label_id=$4 ORDER BY m.version"
	labelHistorySQL   = "SELECT p.revision,p.action,p.version,p.released_by,p.released_at FROM reporting_s01.label_releases p WHERE " + labelSpace + " AND p.label_id=$4 ORDER BY p.revision"
	labelNameSQL      = "SELECT p.name FROM reporting_s01.label_versions p WHERE " + labelSpace + " AND p.label_id=$4 AND p.version=$5"
	labelHeldSQL      = "SELECT coalesce(sum(octet_length(p.source)),0) FROM reporting_s01.label_messages p WHERE " + labelSpace + " AND NOT (p.label_id=$4 AND p.version=$5)"
	labelReleaseSQL   = "INSERT INTO reporting_s01.label_releases(tenant,issuer,subject,label_id,revision,action,version,released_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8)"
	labelReleasedSQL  = "UPDATE reporting_s01.labels p SET revision=$5,updated_at=clock_timestamp() WHERE " + labelSpace + " AND p.id=$4"
	// What is published: a new row, or that of a version PHI refused before L4.
	labelPublishSQL = `INSERT INTO reporting_s01.label_messages(tenant,issuer,subject,label_id,version,name,action,state,source,schema,compiler_version,checksum,settled_at)
VALUES($1,$2,$3,$4,$5,$6,'publish','done',$7,$8,$9,$10,clock_timestamp())
ON CONFLICT (tenant,issuer,subject,label_id,version) DO UPDATE SET name=excluded.name,action='publish',state='done',source=excluded.source,schema=excluded.schema,
compiler_version=excluded.compiler_version,checksum=excluded.checksum,code='',reason='',generation=label_messages.generation+1,asked_at=clock_timestamp(),settled_at=clock_timestamp()`
	labelWithdrawSQL    = "UPDATE reporting_s01.label_messages SET action='withdraw',state='done',source='',schema='',code='',reason='',generation=generation+1,asked_at=clock_timestamp(),settled_at=clock_timestamp() WHERE " + labelMessageKey
	labelPublicationSQL = "SELECT source,schema,compiler_version,checksum FROM reporting_s01.label_messages WHERE " + labelMessageKey + " AND action='publish' AND state<>'refused'"
	labelDeleteSQL      = "UPDATE reporting_s01.labels p SET state='deleted',updated_at=clock_timestamp() WHERE " + labelSpace + " AND p.id=$4"

	labelImageHoldSQL  = "SELECT 1 FROM reporting_s01.label_images p WHERE " + labelSpace + " AND p.id=$4 AND p.sha256=$5 AND p.state='active' FOR SHARE"
	labelImagesSQL     = "SELECT p.id,p.sha256,p.format,p.width,p.height,p.saved_at FROM reporting_s01.label_images p WHERE " + labelSpace + " AND p.state='active'"
	labelImageSQL      = "SELECT p.sha256,p.format,p.width,p.height,p.saved_at,p.data FROM reporting_s01.label_images p WHERE " + labelSpace + " AND p.id=$4 AND p.state='active'"
	labelImageLockSQL  = "SELECT 1 FROM reporting_s01.label_images p WHERE " + labelSpace + " AND p.id=$4 AND p.state='active' FOR UPDATE"
	labelImageNewSQL   = "INSERT INTO reporting_s01.label_images(tenant,issuer,subject,id,sha256,format,width,height,data) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING saved_at"
	labelImageEmptySQL = "UPDATE reporting_s01.label_images p SET state='deleted',data='' WHERE " + labelSpace + " AND p.id=$4"
	// Whether a version of a label that is not deleted names the image ($4 is the element as it is searched for).
	labelImageUsedSQL = `SELECT EXISTS(SELECT 1 FROM reporting_s01.labels p
JOIN reporting_s01.label_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.label_id=p.id
WHERE ` + labelSpace + ` AND p.state='active' AND v.data->'elements' @> $4::jsonb)`
)

var _ labels.Store = (*Store)(nil)

// inTeam runs fn in a transaction of the space; at are the first arguments of its statements, args after them.
func (s *Store) inTeam(ctx context.Context, team r.Identity, fn func(tx pgx.Tx, at func(...any) []any) error) error {
	if e := labels.CheckSpace(team); e != nil {
		return e
	}
	return asIdentity(ctx, s.pool, team, func(tx pgx.Tx) error {
		return fn(tx, func(args ...any) []any { return append([]any{team.Tenant, team.Issuer, team.Subject}, args...) })
	})
}

// labelLockKey is the advisory lock of a space's creations and publications.
func labelLockKey(i r.Identity) string {
	return fmt.Sprintf("reporting.labels:%d:%s:%d:%s", len(i.Tenant), i.Tenant, len(i.Issuer), i.Issuer)
}

// labelRow reads a label's row, with the lock given.
func labelRow(ctx context.Context, tx pgx.Tx, args []any, lock string) (latest, revision int, err error) {
	err = tx.QueryRow(ctx, labelRowSQL+lock, args...).Scan(&latest, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		err = r.ErrNotFound
	}
	return latest, revision, err
}

// standingInto are the places a standing's columns are read into.
func standingInto(v *labels.Standing) []any {
	return []any{&v.Version, &v.Action, &v.Checksum, &v.At, &v.Refused}
}

func labelStandings(ctx context.Context, tx pgx.Tx, args []any, lock string) ([]labels.Standing, error) {
	rows, e := tx.Query(ctx, labelStandingsSQL+lock, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []labels.Standing{}
	for rows.Next() {
		var v labels.Standing
		if e = rows.Scan(standingInto(&v)...); e != nil {
			return nil, e
		}
		v.At = v.At.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// SaveLabel implements labels.Store.
func (s *Store) SaveLabel(ctx context.Context, team r.Identity, saver, id string, expected int, t labels.Template) (labels.Entry, error) {
	if e := labels.CheckSave(team, saver, id, expected, t); e != nil {
		return labels.Entry{}, e
	}
	b, e := labels.Canonical(t)
	if e != nil {
		return labels.Entry{}, e
	}
	if id == "" {
		id = r.NewID()
	}
	entry := labels.Entry{ID: id, Version: expected + 1, SavedBy: saver}
	if entry.Template, e = labels.Decode(b); e != nil {
		return labels.Entry{}, e
	}
	e = s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		if expected == 0 {
			if _, err := tx.Exec(ctx, admitLockSQL, labelLockKey(team)); err != nil {
				return err
			}
			var held int
			if err := tx.QueryRow(ctx, labelsKeptSQL, at()...).Scan(&held); err != nil {
				return err
			}
			if held >= labels.MaxLabels {
				return r.ErrBudget
			}
			if _, err := tx.Exec(ctx, labelInsertSQL, at(id)...); err != nil {
				return err
			}
		} else {
			latest, _, err := labelRow(ctx, tx, at(id), " FOR UPDATE")
			if err != nil {
				return err
			}
			if latest != expected {
				return r.ErrConflict
			}
			if latest >= labels.MaxVersions {
				return r.ErrBudget
			}
			if _, err = tx.Exec(ctx, labelLatestSQL, at(id, entry.Version)...); err != nil {
				return err
			}
		}
		if err := labels.CheckImages(entry.Template, func(ref doctemplates.ImageRef) (bool, error) {
			// The image is held until the version is there: DeleteLabelImage waits, and then finds the version.
			var one int
			err := tx.QueryRow(ctx, labelImageHoldSQL, at(ref.ID, ref.SHA256)...).Scan(&one)
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return err == nil, err
		}); err != nil {
			return err
		}
		return tx.QueryRow(ctx, labelVersionSQL, at(id, entry.Version, t.Name, b, saver)...).Scan(&entry.SavedAt)
	})
	if e != nil {
		return labels.Entry{}, e
	}
	entry.SavedAt = entry.SavedAt.UTC()
	return entry, nil
}

// Label implements labels.Store.
func (s *Store) Label(ctx context.Context, team r.Identity, id string, version int) (labels.Entry, error) {
	if version < 0 || version > labels.MaxVersions {
		return labels.Entry{}, r.ErrNotFound
	}
	out := labels.Entry{ID: id}
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		var b []byte
		var name, digest string
		err := tx.QueryRow(ctx, labelEntrySQL, at(id, version)...).Scan(&out.Version, &name, &b, &digest, &out.SavedBy, &out.SavedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return r.ErrNotFound
		}
		if err != nil {
			return err
		}
		// What the listing says of a version stands beside it and is held to it here.
		if fixturedb.Decode(b, digest, &out.Template) != nil || out.Template.Name != name || labels.Validate(out.Template) != nil {
			return r.ErrIntegrity
		}
		return nil
	})
	if e != nil {
		return labels.Entry{}, e
	}
	out.SavedAt = out.SavedAt.UTC()
	return out, nil
}

// Labels implements labels.Store.
func (s *Store) Labels(ctx context.Context, team r.Identity) ([]labels.Summary, error) {
	out := []labels.Summary{}
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		rows, err := tx.Query(ctx, labelListingSQL, at()...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v := labels.Summary{Standings: []labels.Standing{}}
			var there bool
			var m labels.Standing
			if err = rows.Scan(append([]any{&v.ID, &v.Name, &v.Latest, &v.Revision, &v.SavedAt, &there}, standingInto(&m)...)...); err != nil {
				return err
			}
			if n := len(out); n == 0 || out[n-1].ID != v.ID {
				v.SavedAt = v.SavedAt.UTC()
				out = append(out, v)
			}
			if there {
				m.At = m.At.UTC()
				last := &out[len(out)-1]
				last.Standings = append(last.Standings, m)
			}
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// labelRelease is the state of a label whose row the transaction holds.
func labelRelease(ctx context.Context, tx pgx.Tx, args []any, revision int) (labels.Release, error) {
	out := labels.Release{Revision: revision, History: []labels.Event{}}
	var e error
	if out.Standings, e = labelStandings(ctx, tx, args, ""); e != nil {
		return labels.Release{}, e
	}
	rows, e := tx.Query(ctx, labelHistorySQL, args...)
	if e != nil {
		return labels.Release{}, e
	}
	defer rows.Close()
	for rows.Next() {
		var h labels.Event
		if e = rows.Scan(&h.Revision, &h.Action, &h.Version, &h.By, &h.At); e != nil {
			return labels.Release{}, e
		}
		h.At = h.At.UTC()
		out.History = append(out.History, h)
	}
	if e = rows.Err(); e != nil {
		return labels.Release{}, e
	}
	if e = labels.CheckRecord(out); e != nil {
		return labels.Release{}, e
	}
	return out, nil
}

// LabelRelease implements labels.Store.
func (s *Store) LabelRelease(ctx context.Context, team r.Identity, id string) (labels.Release, error) {
	var out labels.Release
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		// The row is held for the reading, so that a release in between is not half seen.
		_, revision, err := labelRow(ctx, tx, at(id), " FOR SHARE")
		if err != nil {
			return err
		}
		out, err = labelRelease(ctx, tx, at(id), revision)
		return err
	})
	return out, e
}

// released writes a release into the history and answers the label's state after it.
func released(ctx context.Context, tx pgx.Tx, at func(...any) []any, by, id, action string, version, revision int) (labels.Release, error) {
	if _, e := tx.Exec(ctx, labelReleaseSQL, at(id, revision, action, version, by)...); e != nil {
		return labels.Release{}, e
	}
	if _, e := tx.Exec(ctx, labelReleasedSQL, at(id, revision)...); e != nil {
		return labels.Release{}, e
	}
	return labelRelease(ctx, tx, at(id), revision)
}

// PublishLabel implements labels.Store.
func (s *Store) PublishLabel(ctx context.Context, team r.Identity, by, id string, version, expected int, p labels.Publication) (labels.Release, error) {
	if e := labels.CheckPublication(p); e != nil {
		return labels.Release{}, e
	}
	var out labels.Release
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		if _, err := tx.Exec(ctx, admitLockSQL, labelLockKey(team)); err != nil {
			return err
		}
		latest, revision, err := labelRow(ctx, tx, at(id), " FOR UPDATE")
		if err != nil {
			return err
		}
		standings, err := labelStandings(ctx, tx, at(id), " FOR UPDATE")
		if err != nil {
			return err
		}
		if err = labels.CheckRelease(by, labels.Publish, version, expected, revision, latest, standings); err != nil {
			return err
		}
		var name string
		if err = tx.QueryRow(ctx, labelNameSQL, at(id, version)...).Scan(&name); err != nil {
			return err
		}
		var held int64
		if err = tx.QueryRow(ctx, labelHeldSQL, at(id, version)...).Scan(&held); err != nil {
			return err
		}
		if held+int64(len(p.Source)) > labels.MaxStoredSource {
			return r.ErrBudget
		}
		if _, err = tx.Exec(ctx, labelPublishSQL, at(id, version, name, p.Source, string(p.Schema), p.CompilerVersion, p.Checksum)...); err != nil {
			return err
		}
		out, err = released(ctx, tx, at, by, id, labels.Publish, version, expected+1)
		return err
	})
	if e != nil {
		return labels.Release{}, e
	}
	return out, nil
}

// WithdrawLabel implements labels.Store.
func (s *Store) WithdrawLabel(ctx context.Context, team r.Identity, by, id string, version, expected int) (labels.Release, error) {
	var out labels.Release
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		latest, revision, err := labelRow(ctx, tx, at(id), " FOR UPDATE")
		if err != nil {
			return err
		}
		standings, err := labelStandings(ctx, tx, at(id), " FOR UPDATE")
		if err != nil {
			return err
		}
		if err = labels.CheckRelease(by, labels.Withdraw, version, expected, revision, latest, standings); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, labelWithdrawSQL, at(id, version)...); err != nil {
			return err
		}
		out, err = released(ctx, tx, at, by, id, labels.Withdraw, version, expected+1)
		return err
	})
	if e != nil {
		return labels.Release{}, e
	}
	return out, nil
}

// LabelPublication implements labels.Store.
func (s *Store) LabelPublication(ctx context.Context, team r.Identity, id string, version int) (labels.Publication, error) {
	var p labels.Publication
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		if _, _, err := labelRow(ctx, tx, at(id), ""); err != nil {
			return err
		}
		var schema string
		err := tx.QueryRow(ctx, labelPublicationSQL, at(id, version)...).Scan(&p.Source, &schema, &p.CompilerVersion, &p.Checksum)
		if errors.Is(err, pgx.ErrNoRows) {
			return r.ErrUnpublished
		}
		if err != nil {
			return err
		}
		p.Schema = []byte(schema)
		return labels.CheckPublication(p)
	})
	if e != nil {
		return labels.Publication{}, e
	}
	return p, nil
}

// DeleteLabel implements labels.Store.
func (s *Store) DeleteLabel(ctx context.Context, team r.Identity, id string) error {
	return s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		if _, _, err := labelRow(ctx, tx, at(id), " FOR UPDATE"); err != nil {
			return err
		}
		standings, err := labelStandings(ctx, tx, at(id), "")
		if err != nil {
			return err
		}
		if err = labels.CheckDelete(standings); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, labelDeleteSQL, at(id)...)
		return err
	})
}

// SaveLabelImage implements labels.Store.
func (s *Store) SaveLabelImage(ctx context.Context, team r.Identity, data []byte) (labels.Image, error) {
	v, kept, e := labels.CheckImage(team, data)
	if e != nil {
		return labels.Image{}, e
	}
	e = s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		if _, err := tx.Exec(ctx, admitLockSQL, labelLockKey(team)); err != nil {
			return err
		}
		all, err := labelImages(ctx, tx, at())
		if err != nil {
			return err
		}
		if there := slices.IndexFunc(all, func(o labels.Image) bool { return o.SHA256 == v.SHA256 }); there >= 0 {
			v = all[there]
			return nil
		}
		if len(all) >= labels.MaxImages {
			return r.ErrBudget
		}
		v.ID = r.NewID()
		return tx.QueryRow(ctx, labelImageNewSQL, at(v.ID, v.SHA256, v.Format, v.Width, v.Height, kept)...).Scan(&v.SavedAt)
	})
	if e != nil {
		return labels.Image{}, e
	}
	v.SavedAt = v.SavedAt.UTC()
	return v, nil
}

func labelImages(ctx context.Context, tx pgx.Tx, args []any) ([]labels.Image, error) {
	rows, e := tx.Query(ctx, labelImagesSQL+" ORDER BY p.saved_at DESC,p.id COLLATE \"C\"", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []labels.Image{}
	for rows.Next() {
		var v labels.Image
		if e = rows.Scan(&v.ID, &v.SHA256, &v.Format, &v.Width, &v.Height, &v.SavedAt); e != nil {
			return nil, e
		}
		v.SavedAt = v.SavedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// LabelImages implements labels.Store.
func (s *Store) LabelImages(ctx context.Context, team r.Identity) ([]labels.Image, error) {
	var out []labels.Image
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) (err error) {
		out, err = labelImages(ctx, tx, at())
		return err
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// LabelImage implements labels.Store.
func (s *Store) LabelImage(ctx context.Context, team r.Identity, id string) (labels.Image, []byte, error) {
	v := labels.Image{ID: id}
	var data []byte
	e := s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		err := tx.QueryRow(ctx, labelImageSQL, at(id)...).Scan(&v.SHA256, &v.Format, &v.Width, &v.Height, &v.SavedAt, &data)
		if errors.Is(err, pgx.ErrNoRows) {
			return r.ErrNotFound
		}
		if err != nil {
			return err
		}
		return labels.CheckKeptImage(v, data)
	})
	if e != nil {
		return labels.Image{}, nil, e
	}
	v.SavedAt = v.SavedAt.UTC()
	return v, data, nil
}

// DeleteLabelImage implements labels.Store.
func (s *Store) DeleteLabelImage(ctx context.Context, team r.Identity, id string) error {
	return s.inTeam(ctx, team, func(tx pgx.Tx, at func(...any) []any) error {
		var one int
		if err := tx.QueryRow(ctx, labelImageLockSQL, at(id)...).Scan(&one); errors.Is(err, pgx.ErrNoRows) {
			return r.ErrNotFound
		} else if err != nil {
			return err
		}
		element, err := json.Marshal([]any{map[string]any{"image": map[string]string{"id": id}}})
		if err != nil {
			return err
		}
		var used bool
		if err = tx.QueryRow(ctx, labelImageUsedSQL, at(string(element))...).Scan(&used); err != nil {
			return err
		}
		if used {
			return r.ErrConflict
		}
		_, err = tx.Exec(ctx, labelImageEmptySQL, at(id)...)
		return err
	})
}
