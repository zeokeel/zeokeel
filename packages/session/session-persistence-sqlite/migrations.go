// Port of DSH packages/session/session-persistence-sqlite/src/migrations/
// (index.ts, types.ts, frames.ts, cold.ts).
//
// Opens a Segment database at the current schema: creates it in an empty
// file, upgrades an older version one ordered step at a time, and refuses
// anything else. Each step reads only its own SQL files.

package sessionpersistencesqlite

import (
	"errors"
	"fmt"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// MigrationOptions are the store settings and reports a schema upgrade uses.
type MigrationOptions struct {
	Path        string
	Compression EventCompression
	SQL         SqlFiles
	// OnStep receives each step before it runs.
	OnStep func(step Migration)
	// OnSetAside receives each part of the stored data a step set aside.
	OnSetAside func(detail string, err error)
}

// Migration is one upgrade of the stored schema by exactly one version.
type Migration struct {
	From, To int
	Apply    func(db *conn, options MigrationOptions) error
}

// Migrations is every step from the first schema version to the current one.
var Migrations = []Migration{framesMigration, coldMigration}

func tableNames(db *conn, query string) (map[string]bool, error) {
	rows, err := db.all(query)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		name, _ := r.str("name")
		out[name] = true
	}
	return out, nil
}

// prepareSchema brings an opened database to the current schema inside the
// caller's write transaction.
func prepareSchema(db *conn, options MigrationOptions, migrations []Migration) error {
	refuse := func(reason string) error {
		return dsherror.New(fmt.Sprintf(`SQLite persistence database "%s" %s; it is left unchanged`, options.Path, reason), "SESSION_STORAGE_FORMAT", nil)
	}
	pragma := func(name string) (int64, error) {
		r, err := db.get("PRAGMA " + name)
		if err != nil {
			return 0, err
		}
		v, _ := r.int(name)
		return v, nil
	}
	version, err := pragma("user_version")
	if err != nil {
		return err
	}
	application, err := pragma("application_id")
	if err != nil {
		return err
	}
	if version == 0 && application == 0 {
		tables, err := tableNames(db, options.SQL.Text("store/table-names"))
		if err != nil {
			return err
		}
		if len(tables) != 0 {
			return refuse("is not a Session database")
		}
		if _, err := db.exec(options.SQL.Text(fmt.Sprintf("schema/v%d", SchemaVersion))); err != nil {
			return err
		}
		_, err = db.exec(fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = %d", ApplicationID, SchemaVersion))
		return err
	}
	if application != ApplicationID {
		return refuse("belongs to another application")
	}
	if version > SchemaVersion {
		return refuse(fmt.Sprintf("has schema version %d, newer than version %d of this build; open it with the release that wrote it", version, SchemaVersion))
	}
	for version < SchemaVersion {
		var step *Migration
		for i := range migrations {
			if int64(migrations[i].From) == version {
				step = &migrations[i]
				break
			}
		}
		if step == nil {
			return refuse(fmt.Sprintf("has schema version %d, which this build cannot upgrade", version))
		}
		options.OnStep(*step)
		if err := step.Apply(db, options); err != nil {
			return dsherror.New(fmt.Sprintf(`Upgrading SQLite persistence database "%s" from schema version %d to %d failed; `, options.Path, step.From, step.To)+
				"it is left unchanged. Restore a backup, or open it with the release that wrote it", "SESSION_STORAGE_UPGRADE", err)
		}
		version = int64(step.To)
		if _, err := db.exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			return err
		}
	}
	present, err := tableNames(db, options.SQL.Text("store/table-names"))
	if err != nil {
		return err
	}
	for _, name := range Tables {
		if !present[name] {
			return refuse(fmt.Sprintf("has schema version %d without its tables", version))
		}
	}
	return nil
}

// coldMigration upgrades a version 2 event-row database to version 3 in place.
var coldMigration = Migration{From: 2, To: 3, Apply: func(db *conn, options MigrationOptions) error {
	present, err := tableNames(db, options.SQL.Text("upgrade/2-to-3/table-names"))
	if err != nil {
		return err
	}
	for _, name := range []string{"events", "segment_paths", "segments", "sessions"} {
		if !present[name] {
			return errors.New("schema version 2 is stored without the event-row tables")
		}
	}
	_, err = db.exec(options.SQL.Text("upgrade/2-to-3/add-cold-storage"))
	return err
}}

// unreadableType is `events.type` of a row that stands in for stored data
// the frames step could not read.
const unreadableType = "storage/unreadable"

// frameCodecZstd is version 1 `frames.codec` for one Zstandard frame.
const frameCodecZstd = 1

// framesMigration rewrites a frame-layout (version 1) database as event rows
// (version 2). See DSH migrations/frames.ts for the carried-over semantics.
var framesMigration = Migration{From: 1, To: 2, Apply: func(db *conn, options MigrationOptions) error {
	sql := options.SQL
	present, err := tableNames(db, sql.Text("upgrade/1-to-2/table-names"))
	if err != nil {
		return err
	}
	for _, name := range []string{"frames", "traces", "segments", "segment_ancestors"} {
		if !present[name] {
			return errors.New("schema version 1 is stored without the tables of the frame layout")
		}
	}
	if _, err := db.exec(sql.Text("upgrade/1-to-2/retire-v1-objects")); err != nil {
		return err
	}
	if _, err := db.exec(sql.Text("schema/v2")); err != nil {
		return err
	}
	type v1Segment struct {
		uuid      string
		parent    *string
		base      int64
		parentEnd *int64
	}
	rawSegments, err := db.all(sql.Text("upgrade/1-to-2/segments-parents-first"))
	if err != nil {
		return err
	}
	segments := make([]v1Segment, 0, len(rawSegments))
	bases := map[string]int64{}
	for _, r := range rawSegments {
		uuid, ok := r["segment_uuid"].(string)
		base, ok2 := r.int("base_seq")
		if !ok || !ok2 || base < 0 {
			return &zodIssue{"segment", "invalid version 1 Segment row"}
		}
		s := v1Segment{uuid: uuid, base: base}
		if p, ok := r["parent_segment_uuid"].(string); ok {
			s.parent = &p
		}
		if e, ok := r.int("parent_end_seq"); ok {
			s.parentEnd = &e
		}
		segments = append(segments, s)
		bases[uuid] = base
	}
	for _, s := range segments {
		if s.parent == nil {
			continue
		}
		parentBase, ok := bases[*s.parent]
		if !ok {
			return fmt.Errorf(`schema version 1 Segment "%s" names parent "%s", which is not stored`, s.uuid, *s.parent)
		}
		var ended int64
		if s.parentEnd != nil {
			ended = *s.parentEnd
		}
		if s.base != parentBase+ended {
			return fmt.Errorf(`schema version 1 Segment "%s" starts at %d, not at its parent's end %d`, s.uuid, s.base, parentBase+ended)
		}
	}
	for _, s := range segments {
		var parent any
		if s.parent != nil {
			parent = *s.parent
		}
		if _, err := db.run(sql.Text("upgrade/1-to-2/insert-segment"), s.uuid, parent, s.base); err != nil {
			return err
		}
	}
	if _, err := db.exec(sql.Text("upgrade/1-to-2/insert-sessions")); err != nil {
		return err
	}
	insert := sql.Text("upgrade/1-to-2/insert-event")
	orphaned, err := db.all(sql.Text("upgrade/1-to-2/orphan-frames"))
	if err != nil {
		return err
	}
	frames, err := db.all(sql.Text("upgrade/1-to-2/frames-by-segment"))
	if err != nil {
		return err
	}
	var damaged []int64
	standIn := func(segment, seq, time int64) error {
		_, err := db.run(insert, segment, seq, unreadableType, time, nil, nil, nil, EventCodecUnreadable, []byte{})
		return err
	}
	var time int64
	var timeSegment int64 = -1
	for _, raw := range frames {
		rowid, _ := raw.int("frame")
		segment, _ := raw.int("segment_id")
		uuid, _ := raw["segment_uuid"].(string)
		base, _ := raw.int("base_seq")
		start, _ := raw.int("start_seq")
		end, _ := raw.int("end_seq")
		codec, _ := raw.int("codec")
		payload, ok := raw["payload"].([]byte)
		if !ok {
			return &zodIssue{"payload", "expected bytes"}
		}
		if segment != timeSegment {
			time, timeSegment = 0, segment
		}
		setAside := func(err error) {
			if len(damaged) > 0 && damaged[len(damaged)-1] == rowid {
				return
			}
			damaged = append(damaged, rowid)
			options.OnSetAside(fmt.Sprintf("frame at %d of Segment %s", base+start, uuid), err)
		}
		bytes := payload
		if codec == frameCodecZstd {
			bytes, err = zstdDecompress(payload)
		}
		if err != nil {
			setAside(err)
			for seq := base + start; seq < base+end; seq++ {
				if err := standIn(segment, seq, time); err != nil {
					return err
				}
			}
			err = nil
			continue
		}
		texts := strings.Split(string(bytes), "\n")
		for index := int64(0); index < end-start; index++ {
			seq := base + start + index
			if index >= int64(len(texts)) {
				setAside(fmt.Errorf("SQLite frame at %d holds %d of its %d recorded events", start, len(texts), end-start))
				if err := standIn(segment, seq, time); err != nil {
					return err
				}
				continue
			}
			value, parseErr := sf.ParseJSON([]byte(texts[index]))
			var event *sf.Object
			if parseErr == nil {
				event, parseErr = decodeEnvelope(value)
			}
			if parseErr == nil {
				if eventSeq, _ := sf.AsNumber(event.At("seq")); int64(eventSeq) != seq {
					parseErr = fmt.Errorf("SQLite frame event %d is out of sequence", int64(eventSeq))
				}
			}
			if parseErr != nil {
				setAside(parseErr)
				if err := standIn(segment, seq, time); err != nil {
					return err
				}
				continue
			}
			t, _ := sf.AsNumber(event.At("time"))
			time = int64(t)
			r := encodeRow(event, options.Compression)
			if _, err := db.run(insert, append([]any{segment}, r.args()...)...); err != nil {
				return err
			}
		}
	}
	for _, raw := range orphaned {
		rowid, _ := raw.int("frame")
		uuid, _ := raw["segment_uuid"].(string)
		start, _ := raw.int("start_seq")
		damaged = append(damaged, rowid)
		options.OnSetAside(fmt.Sprintf("frame at %d of Segment %s", start, uuid), errors.New("the Segment of this frame is not stored, so no Session reaches it"))
	}
	if len(damaged) > 0 {
		if _, err := db.exec(sql.Text("upgrade/1-to-2/create-frames-set-aside")); err != nil {
			return err
		}
		ids := make([]any, len(damaged))
		for i, id := range damaged {
			ids[i] = float64(id)
		}
		if _, err := db.run(sql.Text("upgrade/1-to-2/set-aside-frames"), sf.Stringify(ids)); err != nil {
			return err
		}
	}
	_, err = db.exec(sql.Text("upgrade/1-to-2/drop-v1-tables"))
	return err
}}
