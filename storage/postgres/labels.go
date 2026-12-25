package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/internal/fixturedb"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The labels, their images and what PHI is to be told of them (L2, migration 025, docs/L2_SCOPE.md; L3, migration 026). A person's call runs in the context of the tenant's
// shared space and carries its predicate; a sender's runs in the worker scope. A creation and a publication take the space's advisory lock, so
// that two of them count one after the other; a change locks the label's row and then its messages, so that a sender does not claim one while
// it is being withdrawn. Every time is the database's clock.

// labelSpace is the predicate of a space ($1..$3).
const labelSpace = "p.tenant=$1 AND p.issuer=$2 AND p.subject=$3"

// labelStanding are the columns a standing is read by.
const labelStanding = "m.version,m.name,m.action,m.state,m.code,m.reason,m.checksum,m.attempts,m.reached,m.asked_at,m.settled_at"

// labelMessageKey names one message ($1..$5).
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
	// One statement, so that a listing never shows a label and its messages of two moments.
	labelListingSQL = `SELECT p.id,v.name,p.latest,p.revision,v.saved_at,m.version IS NOT NULL,coalesce(m.version,0),coalesce(m.name,''),coalesce(m.action,''),coalesce(m.state,''),coalesce(m.code,''),coalesce(m.reason,''),coalesce(m.checksum,''),coalesce(m.attempts,0),coalesce(m.reached,false),coalesce(m.asked_at,v.saved_at),m.settled_at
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
	// The message of a publication: a new one, or that of a version PHI refused.
	labelPublishSQL = `INSERT INTO reporting_s01.label_messages(tenant,issuer,subject,label_id,version,name,action,state,source,schema,compiler_version,checksum)
VALUES($1,$2,$3,$4,$5,$6,'publish','waiting',$7,$8,$9,$10)
ON CONFLICT (tenant,issuer,subject,label_id,version) DO UPDATE SET name=excluded.name,action='publish',state='waiting',source=excluded.source,schema=excluded.schema,
compiler_version=excluded.compiler_version,checksum=excluded.checksum,code='',reason='',attempts=0,check_at=clock_timestamp(),generation=label_messages.generation+1,asked_at=clock_timestamp(),settled_at=NULL`
	// The lease stays: whoever is sending the publication right now has finished before the withdrawal goes out, and what they find out no
	// longer counts, because the generation moved on.
	labelWithdrawSQL = "UPDATE reporting_s01.label_messages SET action='withdraw',state=$6,source='',schema='',code='',reason='',attempts=0,check_at=clock_timestamp(),generation=generation+1,asked_at=clock_timestamp(),settled_at=CASE $6 WHEN 'done' THEN clock_timestamp() END WHERE " + labelMessageKey
	labelDeleteSQL   = "UPDATE reporting_s01.labels p SET state='deleted',updated_at=clock_timestamp() WHERE " + labelSpace + " AND p.id=$4"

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

	claimLabelsSQL = `UPDATE reporting_s01.label_messages m SET generation=m.generation+1,attempts=m.attempts+1,lease_until=clock_timestamp()+$1*interval '1 microsecond'
FROM (SELECT tenant,issuer,subject,label_id,version FROM reporting_s01.label_messages
 WHERE state='waiting' AND check_at<=clock_timestamp() AND (lease_until IS NULL OR lease_until<=clock_timestamp())
 ORDER BY check_at,label_id,version LIMIT $2 FOR UPDATE SKIP LOCKED) d
WHERE m.tenant=d.tenant AND m.issuer=d.issuer AND m.subject=d.subject AND m.label_id=d.label_id AND m.version=d.version
RETURNING m.tenant,m.issuer,m.subject,m.label_id,m.version,m.name,m.action,m.attempts,m.generation,m.source,m.schema,m.compiler_version,m.checksum`
	settleLabelSQL = `UPDATE reporting_s01.label_messages SET state=$7,code=$8,reason=$9,reached=reached OR $10,check_at=clock_timestamp()+$11*interval '1 microsecond',lease_until=NULL,
settled_at=CASE $7 WHEN 'waiting' THEN NULL ELSE clock_timestamp() END,source=CASE $7 WHEN 'refused' THEN '' ELSE source END,schema=CASE $7 WHEN 'refused' THEN '' ELSE schema END
WHERE ` + labelMessageKey + ` AND generation=$6 AND state='waiting' AND lease_until>clock_timestamp()`
)

var (
	_ labels.Store  = (*Store)(nil)
	_ labels.Outbox = (*Store)(nil)
)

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
func standingInto(v *labels.Standing, settled **time.Time) []any {
	return []any{&v.Version, &v.Name, &v.Action, &v.State, &v.Code, &v.Reason, &v.Checksum, &v.Attempts, &v.Reached, &v.AskedAt, settled}
}

func standingTimes(v *labels.Standing, settled *time.Time) {
	v.AskedAt = v.AskedAt.UTC()
	if settled != nil {
		v.SettledAt = settled.UTC()
	}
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
		var settled *time.Time
		if e = rows.Scan(standingInto(&v, &settled)...); e != nil {
			return nil, e
		}
		standingTimes(&v, settled)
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
			standings, err := labelStandings(ctx, tx, at(id), "")
			if err != nil {
				return err
			}
			if err = labels.CheckName(t.Name, standings); err != nil {
				return err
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
			var settled *time.Time
			if err = rows.Scan(append([]any{&v.ID, &v.Name, &v.Latest, &v.Revision, &v.SavedAt, &there}, standingInto(&m, &settled)...)...); err != nil {
				return err
			}
			if n := len(out); n == 0 || out[n-1].ID != v.ID {
				v.SavedAt = v.SavedAt.UTC()
				out = append(out, v)
			}
			if there {
				standingTimes(&m, settled)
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
		if _, err = labels.CheckRelease(by, labels.Publish, version, expected, revision, latest, standings); err != nil {
			return err
		}
		var name string
		if err = tx.QueryRow(ctx, labelNameSQL, at(id, version)...).Scan(&name); err != nil {
			return err
		}
		if err = labels.CheckName(name, standings); err != nil {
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
		state, err := labels.CheckRelease(by, labels.Withdraw, version, expected, revision, latest, standings)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, labelWithdrawSQL, at(id, version, state)...); err != nil {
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

// ClaimLabels implements labels.Outbox.
func (s *Store) ClaimLabels(ctx context.Context, lease time.Duration, limit int) ([]labels.Claim, error) {
	if e := labels.CheckClaim(lease, limit); e != nil {
		return nil, e
	}
	out := []labels.Claim{}
	e := asWorker(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, claimLabelsSQL, lease.Microseconds(), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		var unreadable []labels.Claim
		for rows.Next() {
			var c labels.Claim
			var schema string
			p := &c.Publication
			if err = rows.Scan(&c.Team.Tenant, &c.Team.Issuer, &c.Team.Subject, &c.Label, &c.Version, &c.Name, &c.Action, &c.Attempt, &c.Generation, &p.Source, &schema, &p.CompilerVersion, &p.Checksum); err != nil {
				return err
			}
			if c.Action == labels.Withdraw {
				c.Publication = labels.Publication{}
			} else if p.Schema = []byte(schema); labels.CheckPublication(*p) != nil {
				unreadable = append(unreadable, c)
				continue
			}
			out = append(out, c)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for _, c := range unreadable {
			if err = settleLabel(ctx, tx, c, labels.Outcome{State: labels.StateRefused, Code: labels.CodeIntegrity}); err != nil {
				return err
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

func settleLabel(ctx context.Context, tx pgx.Tx, c labels.Claim, o labels.Outcome) error {
	tag, e := tx.Exec(ctx, settleLabelSQL, c.Team.Tenant, c.Team.Issuer, c.Team.Subject, c.Label, c.Version, c.Generation, o.State, o.Code, o.Reason, o.Reached, o.Again.Microseconds())
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return r.ErrLease
	}
	return nil
}

// SettleLabel implements labels.Outbox.
func (s *Store) SettleLabel(ctx context.Context, c labels.Claim, o labels.Outcome) error {
	if e := labels.CheckOutcome(c, o); e != nil {
		return e
	}
	return asWorker(ctx, s.pool, func(tx pgx.Tx) error { return settleLabel(ctx, tx, c, o) })
}
