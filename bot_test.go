package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"os/exec"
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
	c := Config{Root: t.TempDir(), Users: []int64{7}, Max: 50, Queue: 100, Workers: 1, Timeout: 120, SMTP: &MailConfig{Limit: 17}, Devices: map[string]Device{"pw": {Label: "Книга", Folders: map[string]Folder{"ko": {Path: "/mnt/us/Books", Reader: "ko"}}}}}
	s, e := openStore(c)
	must(t, e)
	t.Cleanup(func() { s.Close() })
	return s
}
func fill(w io.Writer) error { _, e := io.WriteString(w, "book"); return e }

var wifi = Choice{Device: "pw", Folder: "ko", Mode: "auto"}

func TestPlan(t *testing.T) {
	for _, r := range [][4]string{{"a.fb2", "stock", "auto", "a.azw3"}, {"a.epub", "stock", "auto", "a.azw3"}, {"a.fb2", "ko", "auto", "a.fb2"}, {"a.cbz", "stock", "manga", "a.pdf"}, {"a.cbz", "ko", "auto", "a.cbz"}, {"a.cb7", "ko", "auto", "a.cbz"}, {"a.cbr", "amazon", "auto", "a.epub"}, {"a.fb2.zip", "amazon", "auto", "a.epub"}, {"a.pdf", "stock", "auto", "a.pdf"}, {"a.cbr", "ko", "manga", "a.epub"}} {
		out, e := plan(r[0], r[1], r[2])
		must(t, e)
		if out != r[3] {
			t.Fatal(r, out)
		}
	}
	if _, e := plan("x.cbz", "amazon", "keep"); e == nil {
		t.Fatal("invalid Amazon input")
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
func TestPythonState(t *testing.T) {
	s := fixture(t)
	_, e := s.Exec(`INSERT INTO prefs VALUES(7,'{"favorites":{"123":{"device":"pw","folder":"ko","mode":"auto"}},"choice":{"email":"old@kindle.com","mode":"auto"}}');
 INSERT INTO jobs(uid,event,dest,mode,source,output,size,created,state) VALUES
 (7,11,'{"email": "old@kindle.com", "reader": "amazon"}','auto','a.epub','a.epub',4,0,'busy'),
 (7,12,'{"device": "pw","reader":"ko","path":"/mnt/us/Books"}','auto','x.cbz','x.cbz',4,0,'busy');`)
	must(t, e)
	must(t, s.recover())
	p, e := s.prefs(7)
	must(t, e)
	if p.Favorites["123"] != wifi || p.Choice.Email != "old@kindle.com" {
		t.Fatal(p)
	}
	j, e := s.claim()
	must(t, e)
	if j.ID != 2 || j.Dest.Path != "/mnt/us/Books" {
		t.Fatal(j)
	}
	if _, e = s.claim(); e != sql.ErrNoRows {
		t.Error("SMTP retried")
	}
}
func TestQueue(t *testing.T) {
	s := fixture(t)
	id, e := s.enqueue(7, 11, wifi, "том.cbz", 4, fill)
	must(t, e)
	other, e := s.enqueue(7, 11, wifi, "том.cbz", 4, nil)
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
	_, e := s.enqueue(7, 1, wifi, "a.pdf", 4, fill)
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
		if _, e := s.enqueue(7, int64(i), wifi, "file.pdf", size, fill); e == nil {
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
			if r.URL.Path == "/sendMessage" {
				var p struct{ Text string }
				if e := json.NewDecoder(r.Body).Decode(&p); e != nil {
					t.Error(e)
				}
				mu.Lock()
				replies = append(replies, p.Text)
				mu.Unlock()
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
		raw := fmt.Sprintf(`{"update_id":10,"callback_query":{"data":"%s","from":{"id":7},"message":{"chat":{"id":7,"type":"private"}}}}`, data)
		var u Update
		must(t, json.Unmarshal([]byte(raw), &u))
		must(t, b.handle(t.Context(), u))
		p, e := s.prefs(7)
		must(t, e)
		return p
	}
	p := click("dir:pw:ko")
	p = click("mode:" + p.Nonce + ":auto")
	p = click("save:" + p.Nonce)
	if len(p.Favorites) != 1 {
		t.Fatal(p)
	}
	msg.Document = &Doc{"file", "Привет.epub", 4, ""}
	must(t, b.handle(t.Context(), Update{ID: 20, Message: msg}))
	j, e := s.claim()
	must(t, e)
	if j.Output != "Привет.epub" {
		t.Fatal(j)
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
func TestStreamingMail(t *testing.T) {
	var buf bytes.Buffer
	src := bytes.Repeat([]byte{0, 255, 1, 2}, 45000)
	must(t, compose(&buf, "from@example.com", "reader@kindle.com", "Книга.epub", bytes.NewReader(src)))
	msg, e := mail.ReadMessage(&buf)
	must(t, e)
	_, p, e := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	must(t, e)
	part, e := multipart.NewReader(msg.Body, p["boundary"]).NextPart()
	must(t, e)
	if part.FileName() != "Книга.epub" {
		t.Fatal(part.FileName())
	}
	data, e := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	must(t, e)
	if !bytes.Equal(data, src) {
		t.Fatal("attachment damaged")
	}
}
func TestSSHScript(t *testing.T) {
	sh, e := exec.LookPath("sh")
	if e != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	name := "Книга '$(touch bad)'.txt"
	run := func(sum, data string) int {
		cmd := exec.Command(sh, "-c", script("books", name, fmt.Sprintf("%x", sha256.Sum256([]byte(sum)))))
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(data)
		cmd.Stderr = os.Stderr
		_ = cmd.Run()
		return cmd.ProcessState.ExitCode()
	}
	if run("full", "ful") != 43 || run("book", "book") != 0 || run("book", "book") != 0 || run("new", "new") != 42 {
		t.Fatal("checksum/overwrite")
	}
	files, e := os.ReadDir(filepath.Join(dir, "books"))
	must(t, e)
	if len(files) != 1 || files[0].Name() != name {
		t.Fatal(files)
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
		must(t, makePDF(pages, &bounded{&b, 10 * mib}, rtl))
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
	_, e := s.enqueue(7, 1, Choice{Device: "pw", Folder: "ko", Mode: "auto"}, "x.epub", 4, fill)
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
