package jobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite (owner decision 2026-12-04)

	"packrat/internal/tz"
)

// Store keeps job history in SQLite (/var/lib/packrat/packrat.db).
// Packrat's settings stay in TOML; this database is history only.
//
// A job is one JSON document (data). The "last run of this pool's task"
// lookups are asked once per row of the Jobs page, so they have indexes
// on the JSON fields they compare (jobs_pool_task, jobs_smart_dev,
// jobs_pruned), and
// one group's history has jobs_group: a
// query must spell json_extract exactly as the index does to use it.
type Store struct{ db *sql.DB }

// OpenStore opens (and creates) the database.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS jobs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  state TEXT NOT NULL,
  slot TEXT NOT NULL DEFAULT '',
  due INTEGER NOT NULL,
  finished INTEGER NOT NULL DEFAULT 0,
  data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS jobs_state ON jobs(state);
CREATE INDEX IF NOT EXISTS jobs_slot ON jobs(slot);
CREATE INDEX IF NOT EXISTS jobs_finished ON jobs(finished);
CREATE INDEX IF NOT EXISTS jobs_pool_task ON jobs(json_extract(data,'$.pool'), json_extract(data,'$.task'), finished);
CREATE INDEX IF NOT EXISTS jobs_smart_dev ON jobs(json_extract(data,'$.params.dev'), json_extract(data,'$.task'), finished);
CREATE INDEX IF NOT EXISTS jobs_pruned ON jobs(json_extract(data,'$.params.pruned'), finished);
CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v TEXT NOT NULL);`); err != nil {
		db.Close()
		return nil, fmt.Errorf("job database: %w", err)
	}
	// One group's history, newest first, straight from an index. The index
	// is on groupSQL, which changes when a job kind gets a group: an index
	// on an older expression would never be used, so it is built again.
	groupIndex := `CREATE INDEX jobs_group ON jobs(` + groupSQL + `, finished)`
	var have string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='index' AND name='jobs_group'`).Scan(&have); err != nil && !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, fmt.Errorf("job database: %w", err)
	}
	if have != groupIndex {
		if _, err := db.Exec(`DROP INDEX IF EXISTS jobs_group; ` + groupIndex); err != nil {
			db.Close()
			return nil, fmt.Errorf("job database: %w", err)
		}
	}
	// Earlier versions could commit an ID-zero row and replay it. Its
	// effects are unknown, so quarantine it instead of retrying on startup.
	if _, err := db.Exec(`UPDATE jobs SET state='failed', finished=unixepoch(),
		data=json_set(data,'$.id',id,'$.state','failed','$.finished',strftime('%Y-%m-%dT%H:%M:%SZ','now'),
		 '$.outcome','error','$.result','Interrupted job creation. Check for previous runs before retrying.')
		WHERE state IN ('waiting','running') AND json_extract(data,'$.id')=0`); err != nil {
		db.Close()
		return nil, fmt.Errorf("recover job IDs: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Save inserts a job (ID 0) or updates it.
func (s *Store) Save(j *Job) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	fin := int64(0)
	if j.Finished != nil {
		fin = j.Finished.Unix()
	}
	if j.ID == 0 {
		// Readers must never see a runnable row with the placeholder ID.
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		r, err := tx.Exec(`INSERT INTO jobs(state, slot, due, finished, data) VALUES(?,?,?,?,?)`, j.State, j.Slot, j.Due.Unix(), fin, string(b))
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE jobs SET data=json_set(data,'$.id',id) WHERE id=?`, id); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		j.ID = id
		return nil
	}
	_, err = s.db.Exec(`UPDATE jobs SET state=?, slot=?, due=?, finished=?, data=? WHERE id=?`, j.State, j.Slot, j.Due.Unix(), fin, string(b), j.ID)
	return err
}

// Get loads one job.
func (s *Store) Get(id int64) (*Job, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM jobs WHERE id=?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoJob
	}
	if err != nil {
		return nil, err
	}
	var j Job
	err = json.Unmarshal([]byte(data), &j)
	j.ID = id
	return &j, err
}

// ErrNoJob is a job ID that doesn't exist.
var ErrNoJob = errors.New("no such job")

// Active returns waiting and running jobs, oldest due first.
func (s *Store) Active() ([]*Job, error) {
	return s.query(`SELECT id,data FROM jobs WHERE state IN ('waiting','running') ORDER BY due, id`)
}

// History returns finished jobs, newest first.
func (s *Store) History(limit int) ([]*Job, error) {
	return s.query(`SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') ORDER BY finished DESC, id DESC LIMIT ?`, limit)
}

// Kind returns finished jobs of one kind, newest first.
func (s *Store) Kind(kind string, limit int) ([]*Job, error) {
	return s.query(`SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') AND json_extract(data,'$.kind')=? ORDER BY finished DESC, id DESC LIMIT ?`, kind, limit)
}

// HasSlot reports whether a job was already made for a schedule slot.
func (s *Store) HasSlot(slot string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE slot=?`, slot).Scan(&n)
	return n > 0, err
}

// The last-run lookups. Each reads jobs_pool_task or jobs_smart_dev from
// its newest entry (a test checks their query plans).
const (
	lastFinishedSQL = `SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') AND json_extract(data,'$.pool')=? AND json_extract(data,'$.task')=? ORDER BY finished DESC, id DESC LIMIT 1`
	lastOKSQL       = `SELECT finished FROM jobs WHERE state='done' AND json_extract(data,'$.outcome')='ok' AND json_extract(data,'$.pool')=? AND json_extract(data,'$.task')=? ORDER BY finished DESC LIMIT 1`
	lastPrunedSQL   = `SELECT finished FROM jobs WHERE json_extract(data,'$.params.pruned')=? ORDER BY finished DESC LIMIT 1`
	lastSMARTSQL    = `SELECT finished FROM jobs WHERE state='done' AND json_extract(data,'$.outcome')='ok' AND json_extract(data,'$.kind')='smart' AND json_extract(data,'$.params.dev')=? AND json_extract(data,'$.task')=? ORDER BY finished DESC LIMIT 1`
)

// LastFinished returns the newest finished job of a pool and task.
func (s *Store) LastFinished(pool, task string) (*Job, error) {
	js, err := s.query(lastFinishedSQL, pool, task)
	if err != nil || len(js) == 0 {
		return nil, err
	}
	return js[0], nil
}

// LastOK returns when a pool's task last finished without problems.
func (s *Store) LastOK(pool, task string) (time.Time, bool) {
	var fin int64
	err := s.db.QueryRow(lastOKSQL, pool, task).Scan(&fin)
	if err != nil || fin == 0 {
		return time.Time{}, false
	}
	return time.Unix(fin, 0).In(tz.Local()), true
}

// LastSynced returns when a pool's last successful SnapRAID sync step
// ended (a job whose later scrub failed still synced), or its diff found
// nothing to sync: parity was current then too.
func (s *Store) LastSynced(pool string) (time.Time, bool) {
	var fin int64
	err := s.db.QueryRow(`SELECT finished FROM jobs WHERE (json_extract(data,'$.params.synced')='1' OR json_extract(data,'$.params.insync')='1') AND json_extract(data,'$.pool')=? ORDER BY finished DESC LIMIT 1`, pool).Scan(&fin)
	if err != nil || fin == 0 {
		return time.Time{}, false
	}
	return time.Unix(fin, 0).In(tz.Local()), true
}

// LastPruned returns when a restic repository was last pruned (a plan's
// run that pruned it; Phase 13).
func (s *Store) LastPruned(repo string) (time.Time, bool) {
	var fin int64
	err := s.db.QueryRow(lastPrunedSQL, repo).Scan(&fin)
	if err != nil || fin == 0 {
		return time.Time{}, false
	}
	return time.Unix(fin, 0).In(tz.Local()), true
}

// DB is the database, for other history tables (alerts).
func (s *Store) DB() *sql.DB { return s.db }

// Prune deletes finished jobs older than the cut-off (history is kept a year).
func (s *Store) Prune(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM jobs WHERE state NOT IN ('waiting','running') AND finished < ?`, before.Unix())
	return err
}

// Value and SetValue keep small scheduler state (the last tick).
func (s *Store) Value(k string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT v FROM kv WHERE k=?`, k).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetValue(k, v string) error {
	_, err := s.db.Exec(`INSERT INTO kv(k, v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
	return err
}

// Search finds finished jobs, newest first, through the whole history:
// text in the title or pool name and the group (in SQL; "" is every
// group), then keep; it stops at limit matches, never at a number of rows
// read (#123).
func (s *Store) Search(text, group string, keep func(*Job) bool, limit int) ([]*Job, error) {
	q := `SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running')`
	var args []any
	if group != "" {
		// in SQL, so the rows of other groups aren't decoded, logs and all
		q += ` AND ` + groupSQL + `=?`
		args = append(args, group)
	}
	if text != "" {
		like := "%" + strings.ToLower(strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text)) + "%"
		q += ` AND (lower(json_extract(data,'$.title')) LIKE ? ESCAPE '\' OR lower(json_extract(data,'$.pool_name')) LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	q += ` ORDER BY finished DESC, id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() && len(out) < limit {
		var data string
		var id int64
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var j Job
		if err := json.Unmarshal([]byte(data), &j); err != nil {
			return nil, err
		}
		j.ID = id
		if keep == nil || keep(&j) {
			out = append(out, &j)
		}
	}
	return out, rows.Err()
}

func (s *Store) query(q string, args ...any) ([]*Job, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() {
		var data string
		var id int64
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var j Job
		if err := json.Unmarshal([]byte(data), &j); err != nil {
			return nil, err
		}
		j.ID = id
		out = append(out, &j)
	}
	return out, rows.Err()
}

func (s *Store) lastSMARTSuccess(dev, task string) (time.Time, bool) {
	if dev == "" {
		return time.Time{}, false
	}
	var fin int64
	err := s.db.QueryRow(lastSMARTSQL, dev, task).Scan(&fin)
	return time.Unix(fin, 0).In(tz.Local()), err == nil && fin != 0
}
