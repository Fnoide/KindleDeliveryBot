package main

import (
	"archive/zip"
	"bytes"
	"context"

	"database/sql"

	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"

	"net/http"
	"net/http/httptest"

	"os"

	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T) *Store {
	t.Helper()
	c := Config{Root: t.TempDir(), Users: []int64{7}, Max: 50, Queue: 100, Workers: 1, Timeout: 120, Targets: map[string]Dest{choice.Target: testDevice}}
	s, e := openStore(c)
	must(t, e)
	t.Cleanup(func() { s.Close() })
	return s
}
func fill(w io.Writer) error { _, e := io.WriteString(w, "book"); return e }

var testDevice = Dest{Account: "test", Serial: "PW12", Label: "My reader"}
var choice = Choice{Target: targetID(testDevice.Account, testDevice.Serial), Mode: "auto"}

func TestPlan(t *testing.T) {
	for _, r := range [][3]string{{"a.epub", "auto", "a.epub"}, {"a.mobi", "auto", "a.epub"}, {"a.kfx", "auto", "a.epub"}, {"a.cbz", "manga", "a.pdf"}, {"a.cb7", "auto", "a.pdf"}, {"a.cbr", "epub", "a.epub"}, {"a.fb2.zip", "auto", "a.epub"}, {"a.pdf", "manga", "a.pdf"}} {
		out, e := plan(r[0], r[1])
		must(t, e)
		if out != r[2] {
			t.Fatal(r, out)
		}
	}
	for _, ext := range []string{"kfx", "mobi", "cbz", "cbr", "cb7", "azw3"} {
		if _, e := plan("x."+ext, "keep"); e == nil {
			t.Fatal(ext)
		}
	}
	if _, e := cleanName("bad.sh"); e == nil {
		t.Fatal("invalid input")
	}
	name, e := cleanName("../../bad\\x.epub")
	must(t, e)
	if strings.ContainsAny(name, "/\\") {
		t.Fatal(name)
	}
}
func TestLegacyQueue(t *testing.T) {
	s := fixture(t)
	_, e := s.Exec(`INSERT INTO prefs VALUES(7,'{"favorites":{"123":{"device":"pw","mode":"auto"}},"choice":{"email":"old","mode":"auto"}}');
 INSERT INTO jobs(uid,event,dest,mode,source,output,size,created,state) VALUES
 (7,11,'{"email":"old"}','auto','a.epub','a.epub',4,0,'busy'),
 (7,12,'{"device":"pw"}','auto','x.cbz','x.cbz',4,0,'pending');`)
	must(t, e)
	must(t, s.recover())
	p, e := s.prefs(7)
	must(t, e)
	if len(p.Favorites) != 0 || p.Choice.Mode != "" {
		t.Fatal(p)
	}
	if _, e = s.claim(); e != sql.ErrNoRows {
		t.Error("redelivered old job")
	}
	if s.change(7, 2, false) == nil {
		t.Fatal("requeued old job")
	}
}
func TestQueue(t *testing.T) {
	s := fixture(t)
	id, e := s.enqueue(7, 11, choice, "том.cbz", 4, fill)
	must(t, e)
	other, e := s.enqueue(7, 11, choice, "том.cbz", 4, nil)
	must(t, e)
	if id != other {
		t.Fatal(id, other)
	}
	if e = s.change(8, id, true); e == nil {
		t.Fatal("foreign user")
	}
	j, e := s.claim()
	must(t, e)
	must(t, s.finish(j, "pending", "offline", 300))
	if _, e = s.claim(); e != sql.ErrNoRows {
		t.Error("early retry")
	}
	must(t, s.change(7, id, false))
	j, e = s.claim()
	must(t, e)
	must(t, s.finish(j, "done", "", 0))
	if _, e = os.Stat(s.folder(id)); !os.IsNotExist(e) {
		t.Fatal("leftovers")
	}
}
func TestConcurrentClaims(t *testing.T) {
	s := fixture(t)
	_, e := s.enqueue(7, 1, choice, "a.pdf", 4, fill)
	must(t, e)
	var wg sync.WaitGroup
	ids := make(chan int64, 4)
	for range 4 {
		wg.Go(func() {
			j, e := s.claim()
			if e == nil {
				ids <- j.ID
			} else if e != sql.ErrNoRows {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if len(ids) != 1 {
		t.Fatalf("claimed %d times", len(ids))
	}
}
func TestSize(t *testing.T) {
	s := fixture(t)
	for i, size := range []int64{3, 5, 0, 60 * mib} {
		if _, e := s.enqueue(7, int64(i), choice, "file.pdf", size, fill); e == nil {
			t.Fatal(size)
		}
	}
	files, e := os.ReadDir(s.dir)
	must(t, e)
	if len(files) > 0 {
		t.Fatal(files)
	}
}
func TestBot(t *testing.T) {
	s := fixture(t)
	var replies []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/getFile":
			io.WriteString(w, `{"ok":true,"result":{"file_path":"file","file_size":4}}`)
		case "/file":
			io.WriteString(w, "book")
		default:
			if r.URL.Path == "/sendMessage" || r.URL.Path == "/editMessageText" {
				var p struct {
					Text string
					ID   int64 `json:"message_id"`
				}
				if e := json.NewDecoder(r.Body).Decode(&p); e != nil {
					t.Error(e)
				}
				mu.Lock()
				if len(replies) == 0 && r.URL.Path != "/sendMessage" || len(replies) > 0 && (r.URL.Path != "/editMessageText" || p.ID != 123) {
					t.Error("not a single panel", r.URL.Path, p.ID)
				}
				replies = append(replies, p.Text)
				mu.Unlock()
				io.WriteString(w, `{"ok":true,"result":{"message_id":123}}`)
				return
			}
			io.WriteString(w, `{"ok":true,"result":true}`)
		}
	}))
	defer server.Close()
	b := &Bot{s, &Telegram{server.URL + "/", server.URL + "/", "", server.Client()}}
	msg := Message{From: User{ID: 7}, Chat: User{7, "private"}, Text: "/start"}
	group := msg
	group.Chat.Type = "group"
	must(t, b.handle(t.Context(), Update{Message: group}))
	mu.Lock()
	if len(replies) > 0 {
		t.Fatal("group")
	}
	mu.Unlock()
	must(t, b.handle(t.Context(), Update{Message: msg}))
	click := func(data string) Prefs {
		raw := fmt.Sprintf(`{"update_id":10,"callback_query":{"data":"%s","from":{"id":7},"message":{"message_id":123,"chat":{"id":7,"type":"private"}}}}`, data)
		var u Update
		must(t, json.Unmarshal([]byte(raw), &u))
		must(t, b.handle(t.Context(), u))
		p, e := s.prefs(7)
		must(t, e)
		return p
	}
	msg.Document = &Doc{"file", "Привет.fb2", 4, ""}
	must(t, b.handle(t.Context(), Update{ID: 20, Message: msg}))
	p, e := s.prefs(7)
	must(t, e)
	if p.Draft == 0 || !strings.Contains(p.Text, "FB2") {
		t.Fatal(p)
	}
	if _, err := s.claim(); err != sql.ErrNoRows {
		t.Fatal("unconfirmed book was sent")
	}
	must(t, s.recover())
	p = click("kind:" + p.Nonce + ":book")
	if len(p.Rows) != 2 || p.Rows[0][0].Label != "EPUB · преобразовать" {
		t.Fatal(p)
	}
	p = click("format:" + p.Nonce + ":epub")
	p = click("star:" + p.Nonce + ":" + choice.Target)
	if len(p.Favorites) != 1 {
		t.Fatal(p)
	}
	send := "send:" + p.Nonce + ":" + choice.Target
	p = click(send)
	click(send)
	j, e := s.claim()
	must(t, e)
	if j.Output != "Привет.epub" {
		t.Fatal(j)
	}
	if _, err := s.claim(); err != sql.ErrNoRows {
		t.Fatal("double submission")
	}
	must(t, s.finish(j, "failed", "Ошибка", 0))
	must(t, b.result(t.Context(), j, "failed", "Ошибка"))
	msg.Document = &Doc{"file2", "Том.cbz", 4, ""}
	must(t, b.handle(t.Context(), Update{ID: 21, Message: msg}))
	must(t, b.result(t.Context(), j, "failed", "Ошибка"))
	p, e = s.prefs(7)
	must(t, e)
	if !strings.Contains(p.Text, "Том.cbz") || !strings.Contains(p.Text, "Ошибка") {
		t.Fatal(p)
	}
	p = click("kind:" + p.Nonce + ":manga")
	if !strings.Contains(p.Rows[0][0].Label, "90°") {
		t.Fatal(p)
	}
	p = click("spread:" + p.Nonce + ":both")
	if !strings.Contains(p.Rows[0][0].Label, "Справа") {
		t.Fatal(p)
	}
	p = click("direction:" + p.Nonce + ":rtl")
	p = click("format:" + p.Nonce + ":pdf-both-rtl")
	if !strings.Contains(p.Text, "справа налево") {
		t.Fatal(p)
	}
	p = click("back:" + p.Nonce)
	p = click("layoutback:" + p.Nonce)
	p = click("direction:" + p.Nonce + ":ltr")
	if p.Rows[1][0].Data != "format:"+p.Nonce+":epub-both-ltr" {
		t.Fatal(p)
	}
	p = click("layoutback:" + p.Nonce)
	p = click("layoutback:" + p.Nonce)
	p = click("again:" + p.Nonce)
	p = click("kind:" + p.Nonce + ":comic")
	p = click("spread:" + p.Nonce + ":both")
	if p.Rows[0][0].Data != "format:"+p.Nonce+":pdf-both-ltr" {
		t.Fatal(p)
	}
	click("cancel:" + p.Nonce)
	if _, err := s.claim(); err != sql.ErrNoRows {
		t.Fatal("unexpected claim")
	}
	click("stats")
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(replies[len(replies)-1], "МиБ") {
		t.Fatal(replies)
	}
}
func TestLocalAPI(t *testing.T) {
	cache := t.TempDir()
	must(t, os.WriteFile(filepath.Join(cache, "comic.cbz"), []byte("book"), 0600))
	var buf bytes.Buffer
	must(t, copyLocal(cache, "comic.cbz", &buf))
	if buf.String() != "book" {
		t.Fatal(buf.String())
	}
	if copyLocal(cache, "../config.json", &buf) == nil {
		t.Fatal("escape")
	}
}
func TestManga(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "source")
	must(t, sampleComic(file))
	pages, e := unpackPages(file, dir, "cbz", 10*mib)
	must(t, e)
	if len(pages) != 2 || !strings.HasSuffix(pages[0].file, "000001.png") {
		t.Fatal(pages)
	}
	for _, rtl := range []bool{false, true} {
		var b bytes.Buffer
		mode := "comic"
		if rtl {
			mode = "manga"
		}
		must(t, makePDF(pages, &bounded{&b, 10 * mib}, mode))
		if !bytes.Contains(b.Bytes(), []byte("/Count 4 ")) {
			t.Fatal("spread count")
		}
		i := bytes.Index(b.Bytes(), []byte("stream\n"))
		img, e := jpeg.Decode(bytes.NewReader(b.Bytes()[i+7:]))
		must(t, e)
		v, _, _, _ := img.At(20, 10).RGBA()
		if (v > 27000) != rtl {
			t.Fatal("order", v)
		}
	}
	var cbz bytes.Buffer
	must(t, makeCBZ(pages, &cbz))
	z, e := zip.NewReader(bytes.NewReader(cbz.Bytes()), int64(cbz.Len()))
	must(t, e)
	if len(z.File) != 2 {
		t.Fatal("cbz")
	}
}
func TestCache(t *testing.T) {
	s := fixture(t)
	_, e := s.enqueue(7, 1, choice, "x.epub", 4, fill)
	must(t, e)
	j, e := s.claim()
	must(t, e)
	j.Source = "a.cbz"
	j.Output = "a.pdf"
	dir := s.folder(j.ID)
	src := filepath.Join(dir, "source")
	must(t, sampleComic(src))
	result, e := s.cfg.convert(context.Background(), j, dir)
	must(t, e)
	must(t, os.Remove(src))
	cached, e := s.cfg.convert(t.Context(), j, dir)
	must(t, e)
	if result != cached {
		t.Fatal("cache miss")
	}
	if _, e = os.Stat(filepath.Join(dir, "work")); !os.IsNotExist(e) {
		t.Fatal("work")
	}
}
func TestNativeConverters(t *testing.T) {
	bin := os.Getenv("KINDLEBOT_TOOLS")
	if bin == "" {
		t.Skip("set KINDLEBOT_TOOLS")
	}
	s := fixture(t)
	s.cfg.ToolDir = bin
	must(t, testConverter(t.Context(), s.cfg))
}
