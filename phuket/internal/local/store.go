// Package local owns one personal device's task queue. All transitions and
// their visible events commit together. The input is never returned in a list.
package local

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/gofrs/flock"
	_ "modernc.org/sqlite"
)

var (
	ErrConflict = errors.New("任务已变化，请刷新后重新检查")
	ErrMissing  = errors.New("找不到这项任务")
	ErrBusy     = errors.New("这个工作目录已有运行中的 Phuket Agent")
)

const schema = `
PRAGMA foreign_keys=ON;
PRAGMA journal_mode=WAL;
PRAGMA synchronous=FULL;
PRAGMA busy_timeout=4000;
CREATE TABLE IF NOT EXISTS identity(id INTEGER PRIMARY KEY CHECK(id=1), device TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS tasks(
 id TEXT PRIMARY KEY, nonce TEXT NOT NULL UNIQUE, fingerprint TEXT NOT NULL,
 revision INTEGER NOT NULL, state TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL,
 doc TEXT NOT NULL CHECK(json_valid(doc))
);
CREATE INDEX IF NOT EXISTS queue ON tasks(state,updated,id);
CREATE TABLE IF NOT EXISTS inputs(task TEXT PRIMARY KEY REFERENCES tasks(id), body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, task TEXT NOT NULL REFERENCES tasks(id),
 revision INTEGER NOT NULL, state TEXT NOT NULL, note TEXT NOT NULL, at INTEGER NOT NULL,
 UNIQUE(task,revision)
);
CREATE INDEX IF NOT EXISTS task_history ON events(task,seq);
PRAGMA user_version=1;
`

type Store struct {
	db      *sql.DB
	lock    *flock.Flock
	outputs *os.Root
	device  string
}

func safeDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("工作目录必须是实际目录")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("请选择仅本人可以访问的专用工作目录")
	}
	return nil
}

func Open(home string) (*Store, error) {
	if home == "" {
		return nil, errors.New("需要独立工作目录")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if err = safeDirectory(abs); err != nil {
		return nil, err
	}
	for _, name := range []string{"core.lock", "local.sqlite", "local.sqlite-shm", "local.sqlite-wal", "local.sqlite-journal"} {
		info, e := os.Lstat(filepath.Join(abs, name))
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if e == nil && !info.Mode().IsRegular() {
			return nil, errors.New("工作目录含不支持的文件或链接")
		}
	}
	s := &Store{lock: flock.New(filepath.Join(abs, "core.lock"))}
	locked, err := s.lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ErrBusy
	}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	dir := filepath.Join(abs, "outputs")
	if err = safeDirectory(dir); err != nil {
		return nil, err
	}
	s.outputs, err = os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.ToSlash(filepath.Join(abs, "local.sqlite"))
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	s.db, err = sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	s.db.SetMaxOpenConns(1)
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version > 1 {
		return nil, fmt.Errorf("数据版本 %d 高于本程序支持的版本", version)
	}
	if _, err = s.db.Exec(schema); err != nil {
		return nil, err
	}
	if _, err = s.db.Exec("INSERT OR IGNORE INTO identity(id,device) VALUES(1,?)", task.ID()); err != nil {
		return nil, err
	}
	if err = s.db.QueryRow("SELECT device FROM identity WHERE id=1").Scan(&s.device); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}
func (s *Store) Device() string { return s.device }
func (s *Store) Close() error {
	var err error
	if s.db != nil {
		err = s.db.Close()
	}
	if s.outputs != nil {
		err = errors.Join(err, s.outputs.Close())
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return err
}

func event(tx *sql.Tx, t task.Task, note string) error {
	_, err := tx.Exec("INSERT INTO events(task,revision,state,note,at) VALUES(?,?,?,?,?)", t.ID, t.Revision, t.State, note, t.Updated)
	return err
}
func taskRow(row *sql.Row) (task.Task, error) {
	var data string
	var t task.Task
	err := row.Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrMissing
	}
	if err != nil {
		return t, err
	}
	err = json.Unmarshal([]byte(data), &t)
	return t, err
}
func (s *Store) Get(id string) (task.Task, error) {
	return taskRow(s.db.QueryRow("SELECT doc FROM tasks WHERE id=?", id))
}
func (s *Store) Body(id string) (string, error) {
	var body string
	err := s.db.QueryRow("SELECT body FROM inputs WHERE task=?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("快照不可用或已撤销")
	}
	return body, err
}

// Create returns the same task after a lost HTTP acknowledgement. Reusing the
// nonce for a different request always fails, even after a process restart.
func (s *Store) Create(req task.Request, provider string) (task.Task, error) {
	var t task.Task
	if err := req.Validate(); err != nil {
		return t, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	hash := req.Fingerprint()
	var id, saved string
	err = tx.QueryRow("SELECT id,fingerprint FROM tasks WHERE nonce=?", req.Nonce).Scan(&id, &saved)
	if err == nil {
		if saved != hash {
			return t, ErrConflict
		}
		return taskRow(tx.QueryRow("SELECT doc FROM tasks WHERE id=?", id))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	t, err = task.New(req, provider)
	if err != nil {
		return t, err
	}
	doc, err := json.Marshal(t)
	if err != nil {
		return t, err
	}
	if _, err = tx.Exec("INSERT INTO tasks VALUES(?,?,?,?,?,?,?,?)", t.ID, req.Nonce, hash, t.Revision, t.State, t.Created, t.Updated, string(doc)); err != nil {
		return t, err
	}
	if _, err = tx.Exec("INSERT INTO inputs VALUES(?,?)", t.ID, req.Body); err != nil {
		return t, err
	}
	note := "已受理，等待本机规划"
	if t.State == "paused" {
		note = "已保存任务，按要求暂停"
	}
	if err = event(tx, t, note); err != nil {
		return t, err
	}
	return t, tx.Commit()
}

func (s *Store) Change(t task.Task, note string) (task.Task, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	expected := t.Revision
	t.Revision++
	t.Updated = task.Now()
	if t.State == "revoked" {
		t.Facts, t.Draft, t.Digest = "", "", ""
		if _, err = tx.Exec("DELETE FROM inputs WHERE task=?", t.ID); err != nil {
			return t, err
		}
	}
	doc, err := json.Marshal(t)
	if err != nil {
		return t, err
	}
	res, err := tx.Exec("UPDATE tasks SET state=?,revision=?,updated=?,doc=? WHERE id=? AND revision=?",
		t.State, t.Revision, t.Updated, string(doc), t.ID, expected)
	if err != nil {
		return t, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return t, err
	}
	if n != 1 {
		return t, ErrConflict
	}
	if err = event(tx, t, note); err != nil {
		return t, err
	}
	return t, tx.Commit()
}

func (s *Store) Next() (task.Task, error) {
	return taskRow(s.db.QueryRow("SELECT doc FROM tasks WHERE state IN ('queued','writing') ORDER BY state='writing' DESC,updated,id LIMIT 1"))
}

func (s *Store) Interrupted() ([]task.Task, error) {
	rows, err := s.db.Query("SELECT doc FROM tasks WHERE state IN ('active','pausing') ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []task.Task
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var t task.Task
		if err = json.Unmarshal([]byte(data), &t); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

type Summary struct {
	ID       string `json:"id"`
	Goal     string `json:"goal"`
	State    string `json:"state"`
	Name     string `json:"name"`
	Updated  int64  `json:"updated"`
	Revision int64  `json:"revision"`
}

func (s *Store) List() ([]Summary, error) {
	rows, err := s.db.Query(`SELECT id,substr(json_extract(doc, '$.goal'),1,120),state,coalesce(json_extract(doc, '$.name'),''),updated,revision FROM tasks ORDER BY updated DESC,rowid DESC LIMIT 150`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Summary{}
	for rows.Next() {
		var t Summary
		if err := rows.Scan(&t.ID, &t.Goal, &t.State, &t.Name, &t.Updated, &t.Revision); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *Store) Events(id string, after int64) ([]task.Event, error) {
	rows, err := s.db.Query(`SELECT seq,task,revision,state,note,at FROM events WHERE seq>? AND (task=? OR ?='') ORDER BY seq LIMIT 256`, after, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []task.Event{}
	for rows.Next() {
		var e task.Event
		if err := rows.Scan(&e.Seq, &e.Task, &e.Revision, &e.State, &e.Note, &e.At); err != nil {
			return nil, err
		}
		items = append(items, e)
	}
	return items, rows.Err()
}
