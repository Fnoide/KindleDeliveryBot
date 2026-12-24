// Package mtwire is the local pipe protocol between the bot and the
// short-lived Telegram user client. There is deliberately no "send to peer"
// primitive. The peer is pinned during administrator setup.
package mtwire

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type Request struct {
	Dir    string
	Owner  int64
	Action string
	// Only populated at pairing time, from LuCI.
	Ticket, Bot, Hash string
	AppID             int
	Query             string
	Page              Page
	Limit             int64
	Binding           string
	Peer              int64
}
type Pair struct {
	Owner, Peer int64
	Binding     string
	Bot, Hash   string
	AppID       int
	Key         string
}
type Status struct {
	Ticket         string
	Message        string
	QR             string
	Password, Busy bool
	Expires        int64
}
type Page struct {
	ID         int
	Digest     string
	Next, Prev bool
}
type Response struct {
	Error     string
	Text      string
	Page      Page
	Name      string
	Size      int64
	Remaining string
}

var words = regexp.MustCompile(`[\p{L}\p{N}]`)
var command = regexp.MustCompile("^/book_[A-Za-z0-9_-]{1,80}$")

func ValidCommand(s string) bool { return command.MatchString(s) }
func ValidSearch(s string) bool {
	if s != strings.TrimSpace(s) {
		return false
	}
	if s == "" || len([]rune(s)) > 220 || strings.ContainsAny(s, "/@:\r\n") || !words.MatchString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
func Save(path string, v any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(v)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func Read[T any](dir, name string) (v T) {
	b, e := os.ReadFile(filepath.Join(dir, name))
	if e == nil {
		if json.Unmarshal(b, &v) != nil {
			var empty T
			return empty
		}
	}
	return v
}
func Lock(ctx context.Context, dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "active.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		if tryLock(f) == nil {
			return func() { f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, errors.New("resource busy")
		case <-time.After(300 * time.Millisecond):
		}
	}
}
