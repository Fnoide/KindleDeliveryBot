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
	"time"
)

const schema = `
CREATE TABLE IF NOT EXISTS prefs(uid INTEGER PRIMARY KEY,prefs TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS jobs(
 id INTEGER PRIMARY KEY AUTOINCREMENT,uid INTEGER NOT NULL,event INTEGER UNIQUE,
 dest TEXT NOT NULL,mode TEXT NOT NULL,source TEXT NOT NULL,output TEXT NOT NULL,size INTEGER NOT NULL,
 state TEXT DEFAULT 'pending',attempts INTEGER DEFAULT 0,due REAL DEFAULT 0,error TEXT DEFAULT '',created REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS queue_due ON jobs(state,due);
CREATE TABLE IF NOT EXISTS cursor(id INTEGER PRIMARY KEY,value INTEGER);
`

type Store struct {
	*sql.DB
	cfg Config
	dir string
}
type Prefs struct {
	Favorites map[string]Choice `json:"favorites"`
	Choice    Choice            `json:"choice"`
	Nonce     string            `json:"nonce"`
	Enter     bool              `json:"email_input"`
}
type Job struct {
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
	return &Store{db, c, filepath.Join(c.Root, "jobs")}, nil
}
func (s *Store) folder(id int64) string { return filepath.Join(s.dir, strconv.FormatInt(id, 10)) }
func (s *Store) recover() error {
	_, e := s.Exec(`UPDATE jobs SET state='failed',error='Прервано. Проверьте почту перед повтором.' WHERE state='busy' AND coalesce(json_extract(dest,'$.email'),'')!='';
 UPDATE jobs SET state='pending' WHERE state='busy';`)
	if e != nil {
		return e
	}
	files, e := os.ReadDir(s.dir)
	if e != nil {
		return e
	}
	for _, f := range files {
		p := filepath.Join(s.dir, f.Name())
		if f.Name() == ".upload" {
			os.Remove(p)
			continue
		}
		id, e := strconv.ParseInt(f.Name(), 10, 64)
		if e != nil || id <= 0 || s.folder(id) != p || !f.IsDir() {
			continue
		}
		var active bool
		if e = s.QueryRow("SELECT EXISTS(SELECT 1 FROM jobs WHERE id=? AND state IN ('pending','busy','failed'))", id).Scan(&active); e != nil {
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

// Only the update loop writes uploads. Hold the DB lock only during publication.
func (s *Store) enqueue(uid, event int64, x Choice, name string, size int64, copyFile func(io.Writer) error) (int64, error) {
	var id, used int64
	e := s.QueryRow("SELECT id FROM jobs WHERE event=?", event).Scan(&id)
	if e == nil {
		return id, nil
	}
	if e != sql.ErrNoRows {
		return 0, e
	}
	d, e := s.cfg.dest(x)
	if e != nil {
		return 0, e
	}
	name, e = cleanName(name)
	if e != nil {
		return 0, e
	}
	output, e := plan(name, d.Reader, x.Mode)
	if e != nil {
		return 0, e
	}
	if size <= 0 || size > s.cfg.Max*mib {
		return 0, errors.New("пустой файл или превышен max_local_mb")
	}
	if e = s.QueryRow("SELECT coalesce(sum(size),0) FROM jobs WHERE state IN ('pending','failed','busy')").Scan(&used); e != nil {
		return 0, e
	}
	if used+size > s.cfg.Queue*mib || freeSpace(s.dir) < size+64*mib {
		return 0, errors.New("мало места в очереди, проверьте /queue")
	}
	tmp := filepath.Join(s.dir, ".upload")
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
	tx, e := s.Begin()
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(d)
	res, e := tx.Exec("INSERT INTO jobs(uid,event,dest,mode,source,output,size,created) VALUES(?,?,?,?,?,?,?,?)", uid, event, string(raw), x.Mode, name, output, size, time.Now().Unix())
	if e != nil {
		return 0, e
	}
	id, e = res.LastInsertId()
	if e != nil {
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

func readJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var d string
	e := row.Scan(&j.ID, &j.UID, &d, &j.Mode, &j.Source, &j.Output, &j.State, &j.Error, &j.Attempts)
	if e == nil {
		e = json.Unmarshal([]byte(d), &j.Dest)
	}
	return j, e
}
func (s *Store) claim() (Job, error) {
	return readJob(s.QueryRow(`UPDATE jobs SET state='busy',attempts=attempts+1 WHERE id=(
 SELECT id FROM jobs WHERE state='pending' AND due<=? ORDER BY id LIMIT 1) RETURNING `+columns, time.Now().Unix()))
}
func (s *Store) change(uid, id int64, cancel bool) error {
	state := "pending"
	if cancel {
		state = "cancelled"
	}
	r, e := s.Exec("UPDATE jobs SET state=?,attempts=0,due=0,error='' WHERE uid=? AND id=? AND state IN ('pending','failed')", state, uid, id)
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
	if e == nil && (state == "done" || state == "sent") {
		e = os.RemoveAll(s.folder(j.ID))
	}
	return e
}
