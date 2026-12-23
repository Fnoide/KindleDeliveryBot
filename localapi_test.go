package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLocalAPISettings(t *testing.T) {
	login := apiLogin{"42", strings.Repeat("a", 32)}
	if !login.valid() {
		t.Fatal("valid app rejected")
	}
	for _, bad := range []apiLogin{{"1", "not a hash"}, {"0", login.Hash}, {"-1", login.Hash}, {"1\n", login.Hash}, {"123", login.Hash + "0"}, {"1.2", login.Hash}} {
		if bad.valid() {
			t.Fatal("invalid credentials accepted")
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "telegram.json")
	must(t, privateFile(file, login))
	st, e := os.Stat(file)
	must(t, e)
	if runtime.GOOS == "linux" && st.Mode().Perm() != 0600 {
		t.Fatal(st.Mode())
	}
	if _, err := cacheFile(managedCache, managedCache+"/bot/documents/file_2.cbz"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../bad", managedCache + "/../../etc/shadow", managedCache + "-other/a", "/var/lib/telegram-bot-api/bot/file"} {
		if _, err := cacheFile(managedCache, bad); err == nil {
			t.Fatal(bad)
		}
	}
	c := Config{Local: managedCache, Token: "123:dummy"}
	if telegram(c).base != "http://127.0.0.1:8081/bot123:dummy/" {
		t.Fatal("not loopback")
	}
}
func TestLocalLargeTelegramDocument(t *testing.T) {
	s := fixture(t)
	cache := t.TempDir()
	s.cfg.Local = cache
	s.cfg.Max = 500
	s.cfg.Queue = 1024
	f, e := os.Create(filepath.Join(cache, "manga.pdf"))
	must(t, e)
	must(t, f.Truncate(amazonLimit))
	must(t, f.Close())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/getFile":
			fmt.Fprintf(w, `{"ok":true,"result":{"file_path":"/var/lib/telegram-bot-api/manga.pdf","file_size":%d}}`, amazonLimit)
		case "/sendMessage", "/editMessageText":
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":123}}`)
		default:
			t.Errorf("unexpected network operation %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	bot := &Bot{s, &Telegram{srv.URL + "/", srv.URL + "/", cache, srv.Client()}}
	must(t, s.save(7, Prefs{Choice: choice}))
	msg := Message{From: User{ID: 7}, Chat: User{7, "private"}, Document: &Doc{"file", "manga.pdf", amazonLimit, ""}}
	must(t, bot.handle(t.Context(), Update{ID: 975, Message: msg}))
	p, e := s.prefs(7)
	must(t, e)
	if p.Draft == 0 {
		t.Fatal("missing draft")
	}
	_, e = s.submit(7, p.Draft, Choice{Target: choice.Target, Mode: "keep"})
	must(t, e)
	j, e := s.claim()
	must(t, e)
	st, e := os.Stat(filepath.Join(s.folder(j.ID), "source"))
	must(t, e)
	if st.Size() != amazonLimit || j.Output != "manga.pdf" {
		t.Fatal(st.Size(), j.Output)
	}
}

func TestLocalSwitch(t *testing.T) {
	file := luciFile(t)
	dir := filepath.Dir(file)
	account := fakeLogin(t, filepath.Join(dir, "amazon"))
	config, e := readConfig(file, true)
	must(t, e)
	config.Targets = map[string]Dest{targetID(account, "reader"): {Account: account, Serial: "reader", Label: "PW12"}}
	must(t, privateFile(file, config))
	data, e := os.ReadFile(file)
	must(t, e)
	request := localRequest{Action: "local-install", Login: apiLogin{"7", strings.Repeat("b", 32)}, Revision: revision(data)}
	running := false
	operations := make(chan string, 20)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		operations <- r.URL.Path
		if strings.HasSuffix(r.URL.Path, "/logOut") {
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"result":{"id":42}}`)
		}
	}))
	defer mock.Close()
	ops := localServices{
		run: func(service, action string) bool {
			if service == localInit {
				if action == "restart" {
					running = true
				}
				return running
			}
			if action == "start" {
				operations <- "start"
				return true
			}
			return false
		},
		listening: func() bool { return running },
		install:   func() error { return errors.New("bad checksum") },
		telegram: func(c Config) *Telegram {
			base := "/cloud/"
			if c.Local == managedCache {
				base = "/local/"
			}
			return &Telegram{base: mock.URL + base, client: mock.Client()}
		},
	}
	if msg := ops.migrate(t.Context(), file, request); msg != "bad checksum" || len(operations) != 0 {
		t.Fatal(msg)
	}
	ops.install = func() error { return nil }
	if msg := ops.migrate(t.Context(), file, request); !strings.Contains(msg, "getMe") {
		t.Fatal(msg)
	}
	for _, expected := range []string{"/cloud/getMe", "/cloud/logOut", "/local/getMe", "start"} {
		select {
		case got := <-operations:
			if got != expected {
				t.Fatal(got, expected)
			}
		default:
			t.Fatal("missing", expected)
		}
	}
	reply := rpcTest(t, file, "get", rpcRequest{})
	serialized, e := json.Marshal(reply)
	must(t, e)
	if strings.Contains(string(serialized), request.Login.Hash) || !strings.Contains(string(serialized), managedCache) {
		t.Fatal("secret leak or failed switch")
	}
}
