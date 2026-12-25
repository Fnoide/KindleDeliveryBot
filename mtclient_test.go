package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

func TestMTAppLogin(t *testing.T) {
	manual := apiLogin{ID: "123", Hash: strings.Repeat("a", 32)}
	stored := apiLogin{ID: "456", Hash: strings.Repeat("b", 32)}
	for _, tc := range []struct {
		name               string
		input, saved, want apiLogin
		message            string
	}{
		{"missing", apiLogin{}, apiLogin{}, apiLogin{}, "my.telegram.org/apps"},
		{"broken saved", apiLogin{}, apiLogin{ID: "456"}, apiLogin{}, "my.telegram.org/apps"},
		{"use saved", apiLogin{}, stored, stored, ""},
		{"manual override", manual, stored, manual, ""},
		{"only ID", apiLogin{ID: manual.ID}, stored, apiLogin{}, "оба поля"},
		{"only hash", apiLogin{Hash: manual.Hash}, stored, apiLogin{}, "оба поля"},
		{"large ID", apiLogin{ID: "2147483648", Hash: manual.Hash}, stored, apiLogin{}, "оба поля"},
		{"bad hash", apiLogin{ID: manual.ID, Hash: strings.Repeat("x", 32)}, stored, apiLogin{}, "оба поля"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mtAppLogin(tc.input, func() apiLogin {
				if tc.input != (apiLogin{}) {
					t.Fatal("reading saved credentials for manual input")
				}
				return tc.saved
			})
			if got != tc.want || (err == nil) != (tc.message == "") {
				t.Fatal("unexpected credential source or validation result")
			}
			if err != nil && (!strings.Contains(err.Error(), tc.message) ||
				strings.Contains(err.Error(), manual.Hash) || strings.Contains(err.Error(), stored.Hash)) {
				t.Fatal("missing instructions or exposed credentials")
			}
		})
	}
}

func TestMTPrivateSetup(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	cfg := Config{Token: "123:dummy", Users: []int64{7}, Family: FamilyConfig{Group: -333}}
	must(t, privateFile(file, cfg))
	dir = filepath.Join(dir, "mtproto")
	must(t, os.Mkdir(dir, 0700))
	pair := mtwire.Pair{Key: rand.Text(), Hash: "secret-hash", Owner: 7, Peer: 999, Bot: "ExampleBot", Binding: cfg.mtBinding()}
	must(t, mtwire.Save(filepath.Join(dir, "pair.json"), pair))
	key := filepath.Join(dir, pair.Key+".session")
	must(t, os.WriteFile(key, []byte("session-test"), 0600))
	st := mtwire.Status{Ticket: "one-use", Busy: true, QR: "private-image", Expires: time.Now().Unix() + 60}
	status := filepath.Join(dir, "status.json")
	must(t, mtwire.Save(status, st))
	r, e := mtSetup(file, "mt-status", setupRequest{})
	must(t, e)
	if r["own"] != false || r["expires_in"].(int64) <= 0 || r["expires_in"].(int64) > 60 {
		t.Fatal("missing status for other tab")
	}
	raw, _ := json.Marshal(r)
	for _, secret := range []string{pair.Key, pair.Hash, st.Ticket, st.QR} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("secret returned without ticket")
		}
	}
	r, e = mtSetup(file, "mt-status", setupRequest{ID: st.Ticket})
	must(t, e)
	if r["own"] != true || r["qr"] != st.QR {
		t.Fatal("QR missing")
	}
	if _, e = mtSetup(file, "mt-forget", setupRequest{}); e == nil {
		t.Fatal("deleted active login")
	}
	st.Expires = 1
	must(t, mtwire.Save(status, st))
	r, e = mtSetup(file, "mt-status", setupRequest{ID: st.Ticket})
	must(t, e)
	if r["qr"] != nil || r["own"] != nil || r["expires_in"] != nil || r["busy"] != false {
		t.Fatal("expired QR")
	}
	_, e = mtSetup(file, "mt-forget", setupRequest{})
	must(t, e)
	for _, name := range []string{key, status, filepath.Join(dir, "pair.json")} {
		if _, e = os.Stat(name); !os.IsNotExist(e) {
			t.Fatal(name)
		}
	}
}

type zeroStream struct{}

func (zeroStream) Read(buf []byte) (int, error) { clear(buf); return len(buf), nil }
func TestStreamBudget(t *testing.T) {
	s := fixture(t)
	s.cfg.Max = 250
	s.cfg.Queue = 500
	size := int64(4 * mib)
	if os.Getenv("KINDLEBOT_LARGE_STREAM") == "1" {
		size = 200000000
	}
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	id, err := s.enqueue(7, 143, Choice{}, "big.pdf", size, func(w io.Writer) error {
		_, e := io.CopyBuffer(w, io.LimitReader(zeroStream{}, size), make([]byte, 64<<10))
		return e
	})
	must(t, err)
	runtime.ReadMemStats(&b)
	t.Logf("file bytes %d, total Go bytes allocated during stream %d", size, b.TotalAlloc-a.TotalAlloc)
	if b.TotalAlloc-a.TotalAlloc > 16*mib {
		t.Fatal("buffered whole file")
	}
	st, e := os.Stat(filepath.Join(s.folder(id), "source"))
	must(t, e)
	if st.Size() != size {
		t.Fatal("bad size")
	}
	if _, e = s.enqueue(7, 144, Choice{}, "short.pdf", size, fill); e == nil {
		t.Fatal("partial download accepted")
	}
	var n int
	must(t, s.QueryRow("SELECT count(*) FROM jobs").Scan(&n))
	if n != 1 {
		t.Fatal("partial draft")
	}
	if files, _ := os.ReadDir(s.dir); len(files) != 1 {
		t.Fatal("temporary file left behind")
	}
}
func TestMTLockCancellation(t *testing.T) {
	dir := t.TempDir()
	release, e := mtwire.Lock(t.Context(), dir)
	must(t, e)
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = mtwire.Lock(ctx, dir); e == nil {
		t.Fatal("double lock")
	}
}
