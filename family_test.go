package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

func TestFamily(t *testing.T) {
	s := fixture(t)
	s.cfg.accountDir = filepath.Join(s.cfg.Root, "amazon")
	s.cfg.Token = "123:dummy"
	s.cfg.Family = FamilyConfig{Group: -100123, Target: choice.Target, History: true, Queries: true, Search: true, Daily: 1}
	s.cfg.Users = []int64{7, 91}
	s.cfg.Workers = 4
	must(t, s.cfg.validateFamily())
	if s.cfg.Workers != 1 {
		t.Fatal("unbounded workers")
	}
	must(t, os.MkdirAll(s.cfg.mtDir(), 0700))
	must(t, mtwire.Save(filepath.Join(s.cfg.mtDir(), "pair.json"), mtwire.Pair{Owner: 7, Peer: 987, Bot: "ExampleBot", Key: "test", Binding: s.cfg.mtBinding()}))
	f := &Bot{s, &Telegram{base: "https://stub.invalid/"}}
	var banned, seq int64
	var demoted bool
	searches, downloads := 0, 0
	f.api.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var p struct {
			Chat int64 `json:"chat_id"`
			UID  int64 `json:"user_id"`
		}
		if e := json.NewDecoder(r.Body).Decode(&p); e != nil {
			t.Error(e)
		}
		switch r.URL.Path {
		case "/getChatMember":
			if p.Chat != s.cfg.Family.Group {
				t.Error("wrong group")
			}
			status := "member"
			switch {
			case p.UID == 123 && !demoted:
				status = "administrator"
			case p.UID == 91 || p.UID == banned:
				status = "left"
			case p.UID == 90:
				return response(403, `{"ok":false}`), nil
			}
			return response(200, fmt.Sprintf(`{"ok":true,"result":{"user":{"id":%d},"status":"%s"}}`, p.UID, status)), nil
		case "/sendMessage":
			return response(200, `{"ok":true,"result":{"message_id":50}}`), nil
		case "/editMessageText", "/answerCallbackQuery", "/editMessageReplyMarkup", "/deleteMessage":
			return response(200, `{"ok":true,"result":true}`), nil
		default:
			t.Error(r.URL.Path)
			return response(400, ""), nil
		}
	})}
	s.remote = func(ctx context.Context, r mtwire.Request, recv receiveRemote) (mtwire.Response, error) {
		if r.Owner != 7 || r.Dir != s.cfg.mtDir() {
			t.Error("wrong owner")
		}
		switch r.Action {
		case "search":
			searches++
			if !mtwire.ValidSearch(r.Query) {
				t.Error("untrusted request")
			}
			return mtwire.Response{Text: editionPage, Page: mtwire.Page{ID: 5, Next: true}, Remaining: "4"}, nil
		case "next":
			if r.Page.ID != 5 {
				t.Error("lost message")
			}
			return mtwire.Response{Text: editionPage, Page: mtwire.Page{ID: 5, Prev: true}}, nil
		case "book":
			if r.Query != "/book_Test2" {
				t.Error("wrong edition", r.Query)
			}
			downloads++
			return mtwire.Response{}, recv("novel.fb2", int64(len(catalogFB2)), strings.NewReader(catalogFB2))
		default:
			t.Error(r.Action)
			return mtwire.Response{}, nil
		}
	}
	prefs := func(id int64) Prefs { p, e := s.prefs(id); must(t, e); return p }
	step := func(uid int64, input string) Prefs {
		t.Helper()
		seq++
		var u Update
		if strings.HasPrefix(input, "!") {
			data := strings.ReplaceAll(input[1:], "$", prefs(uid).Nonce)
			raw := fmt.Sprintf(`{"callback_query":{"data":%q,"from":{"id":%d},"message":{"chat":{"type":"private","id":%d},"message_id":50}}}`, data, uid, uid)
			must(t, json.Unmarshal([]byte(raw), &u))
		} else {
			u.Message = Message{From: User{ID: uid}, Chat: User{uid, "private"}, Text: input}
		}
		u.ID = seq
		must(t, f.handle(t.Context(), u))
		f.tasks.Wait()
		return prefs(uid)
	}
	for _, uid := range []int64{90, 91} {
		if p := step(uid, "/start"); p.Panel != 0 {
			t.Fatal("group bypass", uid)
		}
	}
	demoted = true
	if step(7, "/start").Panel != 0 {
		t.Fatal("bot lacks admin rights")
	}
	demoted = false
	if p := step(8, "/start"); p.Panel != 50 || !strings.Contains(p.Text, testDevice.Label) {
		t.Fatal(p)
	}
	if p := step(8, "/inbox"); p.Text != stale.Error() {
		t.Fatal("inbox leak")
	}
	if p := step(8, "/stats"); p.Text != stale.Error() {
		t.Fatal("admin leak")
	}
	f.cfg.Family.Search = false
	if p := step(8, "/zlib"); p.Z != nil {
		t.Fatal("search disabled")
	}
	f.cfg.Family.Search = true
	step(8, "/zlib")
	for _, in := range []string{"@anotherBot", "x\n/start", "https://example.test", "T /book_test"} {
		p := step(8, in)
		if p.Z == nil || p.Z.Query != "" {
			t.Fatal(p)
		}
	}
	step(8, "Test")
	banned = 8
	step(8, "!shared:$:search")
	if searches != 0 {
		t.Fatal("removed user")
	}
	banned = 0
	other := Dest{Account: "secret", Serial: "another", Label: "private reader"}
	key := targetID(other.Account, other.Serial)
	f.cfg.Targets[key] = other
	for _, uid := range []int64{7, 8} {
		step(uid, "/start")
		step(uid, "!library")
		step(uid, "Толстой")
		step(uid, "!shared:$:language")
		step(uid, "!shared:$:epub")
		p := step(uid, "!shared:$:search")
		if p.Z == nil || len(p.Z.Books) != 2 || !p.Z.Page.Next || !strings.Contains(p.Text, "остаток") {
			t.Fatal(p)
		}
	}
	if searches != 1 {
		t.Fatal("cache missing")
	}
	p := step(8, "!shared:$:next")
	if !p.Z.Page.Prev || prefs(7).Z.Page.Prev {
		t.Fatal("menus collided")
	}
	step(8, "!shared:$:1")
	p = step(8, "!shared:$:favorite")
	if !strings.Contains(fmt.Sprint(p.Rows), "Убрать") {
		t.Fatal("star")
	}
	step(7, "/start")
	if p = step(7, "!stars:0"); p.Z == nil || len(p.Z.Books) != 1 {
		t.Fatal(p)
	}
	p = step(8, "!shared:$:book")
	if p.Draft == 0 || !strings.Contains(p.Text, "novel.fb2") {
		t.Fatal(p)
	}
	id := p.Draft
	if _, _, e := f.draft(7, id); e == nil {
		t.Fatal("foreign draft")
	}
	step(8, "!kind:$:book")
	p = step(8, "!format:$:epub")
	if strings.Contains(fmt.Sprint(p.Rows), other.Label) || !strings.Contains(fmt.Sprint(p.Rows), testDevice.Label) {
		t.Fatal(p.Rows)
	}
	if _, e := f.submit(8, id, Choice{Target: key, Mode: "epub"}); e == nil {
		t.Fatal("foreign device")
	}
	step(8, "!send:$:"+choice.Target)
	j, e := f.claim()
	must(t, e)
	if j.UID != 8 || !f.validJob(t.Context(), j) {
		t.Fatal("guest rejected")
	}
	banned = 8
	if f.validJob(t.Context(), j) {
		t.Fatal("stale authorization")
	}
	banned = 0
	must(t, f.finish(j, "accepted", "", 0))
	step(7, "/start")
	if p = step(7, "!history:0"); !strings.Contains(p.Text, "novel.epub") {
		t.Fatal(p)
	}
	step(7, "/start")
	if p = step(7, "!queries:0"); len(p.Z.Keys) != 1 {
		t.Fatal(p)
	}
	step(8, "/start")
	step(8, "!stars:0")
	p = step(8, "!shared:$:0")
	if !strings.Contains(p.Text, "уже отправляли") {
		t.Fatal(p)
	}
	p = step(8, "!shared:$:book")
	if !strings.Contains(p.Text, "лимит") || downloads != 1 {
		t.Fatal(p)
	}
	step(7, "/start")
	step(7, "!stars:0")
	step(7, "!shared:$:0")
	p = step(7, "!shared:$:book")
	if p.Draft == 0 || downloads != 2 {
		t.Fatal("shared limit confused with personal", p)
	}
	unlock, e := f.conversionLock(t.Context())
	must(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if done, e := f.acquire(ctx); e == nil {
		done()
		t.Fatal("overlap")
	}
	if release, e := mtwire.Lock(ctx, f.cfg.mtDir()); e == nil {
		release()
		t.Fatal("session lock")
	}
	unlock()
	release, e := mtwire.Lock(t.Context(), f.cfg.mtDir())
	must(t, e)
	release()
	step(8, "/zlib Test")
	f.cfg.Family.Group--
	step(8, "!shared:$:search")
	if searches != 1 {
		t.Fatal("stale scope")
	}
}
