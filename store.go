package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const schema = `
CREATE TABLE IF NOT EXISTS family_jobs(job_id INTEGER PRIMARY KEY, scope TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS family_search(scope TEXT, query TEXT, created INTEGER, payload TEXT, PRIMARY KEY(scope,query));
CREATE TABLE IF NOT EXISTS family_books(scope TEXT, command TEXT, data TEXT, starred INTEGER DEFAULT 0, PRIMARY KEY(scope,command));
CREATE TABLE IF NOT EXISTS family_downloads(scope TEXT, event INTEGER, uid INTEGER, command TEXT, created INTEGER, job_id INTEGER, PRIMARY KEY(scope,event));
CREATE INDEX IF NOT EXISTS download_time ON family_downloads(scope,uid,created);
CREATE TABLE IF NOT EXISTS family_status(scope TEXT PRIMARY KEY, remaining TEXT, updated INTEGER);

CREATE TABLE IF NOT EXISTS prefs(uid INTEGER PRIMARY KEY,prefs TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS jobs(
 id INTEGER PRIMARY KEY AUTOINCREMENT,uid INTEGER NOT NULL,event INTEGER UNIQUE,
 dest TEXT NOT NULL,mode TEXT NOT NULL,source TEXT NOT NULL,output TEXT NOT NULL,size INTEGER NOT NULL,
 state TEXT DEFAULT 'pending',attempts INTEGER DEFAULT 0,due REAL DEFAULT 0,error TEXT DEFAULT '',created REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS queue_due ON jobs(state,due);
CREATE TABLE IF NOT EXISTS job_covers(job_id INTEGER PRIMARY KEY, jpeg BLOB NOT NULL);
CREATE TRIGGER IF NOT EXISTS drop_job_cover AFTER UPDATE OF state ON jobs
WHEN NEW.state IN ('accepted','done','cancelled') OR NEW.mode='keep'
BEGIN DELETE FROM job_covers WHERE job_id=NEW.id; END;
CREATE TABLE IF NOT EXISTS cursor(id INTEGER PRIMARY KEY,value INTEGER);
`

const queueUsage = `SELECT coalesce(sum(size + coalesce(length(jpeg),0)),0)
FROM jobs LEFT JOIN job_covers ON job_id=jobs.id WHERE state IN ('draft','pending','busy','failed')`

type Store struct {
	*sql.DB
	cfg     Config
	dir     string
	pending sync.Map
	slots   chan struct{}
	heavy   chan struct{}
	remote  remoteFn
	tasks   sync.WaitGroup
	panels  sync.Map // per-chat locks shared by the poller and queue workers
}
type Prefs struct {
	Gallery   *gallery          `json:"gallery,omitempty"`
	ZName     string            `json:"z_name,omitempty"`
	Z         *zSession         `json:"z_session,omitempty"`
	WaitCover bool              `json:"wait_cover,omitempty"`
	Favorites map[string]Choice `json:"favorites"`
	Choice    Choice            `json:"choice"`
	Nonce     string            `json:"nonce"`
	Draft     int64             `json:"draft,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	Spread    string            `json:"spread,omitempty"`
	Direction string            `json:"direction,omitempty"`
	Panel     int64             `json:"panel,omitempty"`
	Text      string            `json:"text,omitempty"`
	Rows      Rows              `json:"rows,omitempty"`
	Watch     int64             `json:"watch,omitempty"`
}
type Job struct {
	Cover                              []byte
	ID, UID                            int64
	Dest                               Dest
	Mode, Source, Output, State, Error string
	Attempts                           int
}

func openStore(c Config) (*Store, error) {
	for _, dir := range []string{"jobs", "inbox"} {
		if e := os.MkdirAll(filepath.Join(c.Root, dir), 0700); e != nil {
			return nil, e
		}
	}
	db, e := sql.Open("sqlite", filepath.Join(c.Root, "queue.sqlite"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if _, e = db.Exec("PRAGMA busy_timeout=10000;" + schema); e != nil {
		db.Close()
		return nil, e
	}
	return &Store{DB: db, cfg: c, slots: make(chan struct{}, 8), heavy: make(chan struct{}, 1), remote: runRemote, dir: filepath.Join(c.Root, "jobs")}, nil
}
func (s *Store) folder(id int64) string { return filepath.Join(s.dir, strconv.FormatInt(id, 10)) }
func (s *Store) recover() error {
	_, e := s.Exec(`UPDATE jobs SET state='failed',error='Старая доставка отключена. Отправьте файл заново через /start.' WHERE state IN ('busy','pending') AND coalesce(json_extract(dest,'$.account'),'')='';
 UPDATE jobs SET state='failed',error='Отправка прервана. Проверьте библиотеку Amazon перед повтором.' WHERE state='busy';`)
	if e != nil {
		return e
	}
	files, e := os.ReadDir(s.dir)
	if e != nil {
		return e
	}
	for _, f := range files {
		p := filepath.Join(s.dir, f.Name())
		if f.Name() == ".upload" || strings.HasPrefix(f.Name(), ".upload-") {
			os.Remove(p)
			continue
		}
		id, e := strconv.ParseInt(f.Name(), 10, 64)
		if e != nil || id <= 0 || s.folder(id) != p || !f.IsDir() {
			continue
		}
		var active bool
		if e = s.QueryRow("SELECT EXISTS(SELECT 1 FROM jobs WHERE id=? AND state IN ('draft','pending','busy','failed'))", id).Scan(&active); e != nil {
			return e
		}
		if !active {
			e = os.RemoveAll(p)
		} else {
			e = os.RemoveAll(filepath.Join(p, "work"))
		}
		if e != nil {
			return e
		}
	}
	return nil
}
func (s *Store) prefs(uid int64) (Prefs, error) {
	var p Prefs
	var b string
	e := s.QueryRow("SELECT prefs FROM prefs WHERE uid=?", uid).Scan(&b)
	if e == nil {
		e = json.Unmarshal([]byte(b), &p)
	} else if e == sql.ErrNoRows {
		e = nil
	}
	if p.Draft == 0 {
		p.Choice = Choice{}
	}
	for k, v := range p.Favorites {
		if v.Target == "" {
			delete(p.Favorites, k)
		}
	}
	if p.Favorites == nil {
		p.Favorites = map[string]Choice{}
	}
	return p, e
}
func (s *Store) save(uid int64, p Prefs) error {
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	_, e = s.Exec("INSERT OR REPLACE INTO prefs VALUES(?,?)", uid, string(b))
	return e
}

// Stage Telegram downloads before acquiring the queue write lock.
func (s *Store) enqueue(uid, event int64, x Choice, name string, size int64, copyFile func(io.Writer) error) (int64, error) {
	var id, used int64
	e := s.QueryRow("SELECT id FROM jobs WHERE event=?", event).Scan(&id)
	if e == nil {
		return id, nil
	}
	if e != sql.ErrNoRows {
		return 0, e
	}
	name, e = cleanName(name)
	if e != nil {
		return 0, e
	}
	var d Dest
	output := name
	if x != (Choice{}) {
		d, e = s.cfg.dest(x)
		if e != nil {
			return 0, e
		}
		output, e = plan(name, x.Mode)
		if e != nil {
			return 0, e
		}
		if _, layout := parseLayout(x.Mode); !layout && output == name && size > amazonLimit {
			return 0, errTooBig
		}
	}
	if size <= 0 || size > s.cfg.Max*mib {
		return 0, errors.New("пустой файл или превышен max_local_mb")
	}
	if e = s.QueryRow(queueUsage).Scan(&used); e != nil {
		return 0, e
	}
	if used+size > s.cfg.Queue*mib || freeSpace(s.dir) < size+64*mib {
		return 0, errors.New("мало места в очереди, проверьте /queue")
	}
	tmp := filepath.Join(s.dir, ".upload-"+nonce())
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return 0, e
	}
	defer os.Remove(tmp)
	w := &bounded{f, size}
	e = copyFile(w)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return 0, e
	}
	if ce != nil {
		return 0, ce
	}
	if w.left != 0 {
		return 0, errors.New("файл загружен не полностью")
	}
	return s.publish(uid, event, d, x.Mode, name, output, size, tmp, nil)
}
func (s *Store) publish(uid int64, event any, d Dest, mode, name, output string, size int64, tmp string, cover []byte) (int64, error) {
	tx, e := s.Begin()
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(d)
	state := "pending"
	if mode == "" {
		state = "draft"
	}
	res, e := tx.Exec("INSERT INTO jobs(uid,event,dest,mode,source,output,size,created,state) VALUES(?,?,?,?,?,?,?,?,?)", uid, event, string(raw), mode, name, output, size, time.Now().Unix(), state)
	if e != nil {
		return 0, e
	}
	id, e := res.LastInsertId()
	if e != nil {
		return 0, e
	}
	if s.cfg.family() {
		if _, e = tx.Exec("INSERT INTO family_jobs VALUES(?,?)", id, s.cfg.scope()); e != nil {
			return 0, e
		}
	}
	if len(cover) > 0 {
		if _, e = tx.Exec("INSERT INTO job_covers VALUES(?,?)", id, cover); e != nil {
			return 0, e
		}
	}
	if e = s.checkQueue(tx); e != nil {
		return 0, e
	}
	folder := s.folder(id)
	if e = os.Mkdir(folder, 0700); e != nil {
		return 0, e
	}
	if e = os.Rename(tmp, filepath.Join(folder, "source")); e != nil {
		os.Remove(folder)
		return 0, e
	}
	if e = tx.Commit(); e != nil {
		return 0, e
	}
	return id, nil
}

type bounded struct {
	w    io.Writer
	left int64
}

func (b *bounded) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		return 0, errors.New("превышен размер файла")
	}
	n, e := b.w.Write(p)
	b.left -= int64(n)
	return n, e
}

const columns = "id,uid,dest,mode,source,output,state,error,attempts"

type scanner interface{ Scan(...any) error }

func readJob(row scanner) (Job, error) {
	var j Job
	e := j.scan(row)
	return j, e
}
func (j *Job) scan(row scanner, extra ...any) error {
	var d string
	args := []any{&j.ID, &j.UID, &d, &j.Mode, &j.Source, &j.Output, &j.State, &j.Error, &j.Attempts}
	e := row.Scan(append(args, extra...)...)
	if e == nil {
		e = json.Unmarshal([]byte(d), &j.Dest)
	}
	return e
}
func (s *Store) claim() (Job, error) {
	var j Job
	row := s.QueryRow(`UPDATE jobs SET state='busy',attempts=attempts+1 WHERE id=(
 SELECT id FROM jobs WHERE state='pending' AND due<=? ORDER BY id LIMIT 1) RETURNING `+columns+`,(SELECT jpeg FROM job_covers WHERE job_id=jobs.id)`, time.Now().Unix())
	e := j.scan(row, &j.Cover)
	return j, e
}
func (s *Store) draft(uid, id int64) (string, int64, error) {
	var name string
	var size int64
	e := s.QueryRow("SELECT source,size FROM jobs WHERE uid=? AND id=? AND state='draft'", uid, id).Scan(&name, &size)
	if e == sql.ErrNoRows {
		e = stale
	}
	return name, size, e
}

// A draft occupies queue space but cannot be claimed until the user picks a
// destination. A repeated button press cannot submit the same file twice.
func (s *Store) submit(uid, id int64, x Choice) (string, error) {
	if !s.cfg.canTarget(uid, x.Target) {
		return "", stale
	}
	name, size, e := s.draft(uid, id)
	if e != nil {
		return "", e
	}
	dest, e := s.cfg.dest(x)
	if e != nil {
		return "", e
	}
	output, e := plan(name, x.Mode)
	if e != nil {
		return "", e
	}
	if _, layout := parseLayout(x.Mode); !layout && output == name && size > amazonLimit {
		return "", errTooBig
	}
	if x.Mode == "cover" {
		ok, err := s.hasCover(uid, id)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errCoverRequired
		}
	}
	raw, _ := json.Marshal(dest)
	tx, e := s.Begin()
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	r, e := tx.Exec("UPDATE jobs SET dest=?,mode=?,output=?,state='pending' WHERE uid=? AND id=? AND state='draft'", string(raw), x.Mode, output, uid, id)
	if e != nil {
		return "", e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return "", stale
	}
	if s.cfg.family() {
		_, e = tx.Exec("INSERT OR REPLACE INTO family_jobs VALUES(?,?)", id, s.cfg.scope())
	} else {
		_, e = tx.Exec("DELETE FROM family_jobs WHERE job_id=?", id)
	}
	if e != nil {
		return "", e
	}
	return output, tx.Commit()
}

func (s *Store) change(uid, id int64, cancel bool) error {
	state := "pending"
	if cancel {
		state = "cancelled"
	} else {
		j, e := readJob(s.QueryRow("SELECT "+columns+" FROM jobs WHERE uid=? AND id=?", uid, id))
		if e != nil || !s.cfg.enabled(j.Dest) {
			return errors.New("Маршрут отключён. Отправьте файл заново через /start")
		}
	}
	r, e := s.Exec("UPDATE jobs SET state=?,attempts=0,due=0,error='' WHERE uid=? AND id=? AND (state IN ('pending','failed') OR (state='draft' AND ?='cancelled'))", state, uid, id, state)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return fmt.Errorf("задание недоступно для изменения")
	}
	if cancel {
		return os.RemoveAll(s.folder(id))
	}
	return nil
}
func (s *Store) finish(j Job, state, msg string, delay int) error {
	_, e := s.Exec("UPDATE jobs SET state=?,error=?,due=? WHERE id=?", state, msg, time.Now().Unix()+int64(delay), j.ID)
	if e == nil && (state == "accepted" || state == "done") {
		e = os.RemoveAll(s.folder(j.ID))
	}
	return e
}
