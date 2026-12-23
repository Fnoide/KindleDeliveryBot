package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/stk"
)

func TestRetryAfterUpgrade(t *testing.T) {
	s := fixture(t)
	raw, e := json.Marshal(testDevice)
	must(t, e)
	_, e = s.Exec("INSERT INTO jobs(id,uid,event,dest,mode,source,output,size,created,state,error) VALUES(4,7,10,?,'auto','book.fb2','book.epub',4,0,'failed','HTTP 400')", string(raw))
	must(t, e)
	must(t, os.Mkdir(s.folder(4), 0700))
	must(t, os.WriteFile(filepath.Join(s.folder(4), "source"), []byte("book"), 0600))
	must(t, s.recover())
	if _, e := s.claim(); e != sql.ErrNoRows {
		t.Fatal("automatic retry")
	}
	must(t, s.change(7, 4, false))
	j, e := s.claim()
	must(t, e)
	if j.ID != 4 || j.Dest != testDevice || j.Output != "book.epub" {
		t.Fatal(j)
	}
	if _, e = os.Stat(filepath.Join(s.folder(4), "source")); e != nil {
		t.Fatal(e)
	}
}

func TestDrafts(t *testing.T) {
	s := fixture(t)
	id, e := s.enqueue(7, 100, Choice{}, "book.fb2", 4, fill)
	must(t, e)
	again, e := s.enqueue(7, 100, Choice{}, "book.fb2", 4, nil)
	must(t, e)
	if again != id {
		t.Fatal("duplicate upload")
	}
	if _, err := s.submit(8, id, choice); err == nil {
		t.Fatal("wrong owner")
	}
	if err := s.change(7, id, false); err == nil {
		t.Fatal("retry bypassed confirmation")
	}
	if _, err := s.claim(); err != sql.ErrNoRows {
		t.Fatal("draft in queue")
	}
	s.cfg.Queue = 1
	if _, e = s.enqueue(7, 101, Choice{}, "book.fb2", mib, nil); e == nil {
		t.Fatal("missing quota")
	}
	must(t, s.recover())
	out, e := s.submit(7, id, Choice{Target: choice.Target, Mode: "epub"})
	must(t, e)
	if out != "book.epub" {
		t.Fatal(out)
	}
	if _, err := s.submit(7, id, choice); err == nil {
		t.Fatal("duplicate submission")
	}
	id, e = s.enqueue(7, 102, Choice{}, "book.fb2", 4, fill)
	must(t, e)
	must(t, s.change(7, id, true))
	if _, e = os.Stat(s.folder(id)); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestOptions(t *testing.T) {
	for _, tc := range []struct{ name, kind, want string }{
		{"a.cb7", "manga", "pdf-both-rtl epub-both-rtl"}, {"a.cbr", "comic", "pdf-both-ltr epub-both-ltr"},
		{"a.cbz", "book", "auto"}, {"a.fb2.zip", "book", "epub"}, {"a.fb2", "book", "epub"},
		{"a.txt", "book", "keep epub"}, {"a.epub", "book", "keep cover"}, {"a.pdf", "book", "keep cover"}, {"a.pdf", "manga", "pdf-both-rtl"},
		{"a.mobi", "comic", "pdf-both-ltr epub-both-ltr"}, {"a.mobi", "book", "epub pdf-whole-ltr"}, {"a.doc", "book", "keep"}, {"a.odt", "book", ""},
	} {
		var got []string
		for _, o := range (Config{}).question(tc.name, 42, tc.kind, "both", "rtl").Formats {
			got = append(got, o.Data)
			if _, err := plan(tc.name, o.Data); err != nil || strings.Contains(o.Label, "Авто") {
				t.Fatal(tc, o)
			}
		}
		if strings.Join(got, " ") != tc.want {
			t.Fatal(tc, got)
		}
	}
	if len((Config{}).question("file.epub", amazonLimit+1, "book", "", "").Formats) != 0 {
		t.Fatal("oversize")
	}
	if httpsPort("0.0.0.0:8443 [::]:8443") != 8443 || httpsPort("65536") != 443 {
		t.Fatal("https port")
	}
}
func TestPanelFallback(t *testing.T) {
	for _, tt := range []struct {
		code         int
		msg          string
		send, failed bool
	}{
		{400, "Bad Request: message to edit not found", true, false},
		{400, "Bad Request: MESSAGE_ID_INVALID", true, false},
		{400, "Bad Request: MESSAGE_NOT_FOUND", true, false},
		{400, "Bad Request: message can't be edited", true, false},
		{400, "Bad Request: MESSAGE_EDIT_TIME_EXPIRED", true, false},
		{400, "Bad Request: MESSAGE_NOT_MODIFIED", false, false},
		{400, "Bad Request: message is not modified", false, false},
		{400, "Bad Request: message is too long", false, true},
		{403, "Forbidden: bot was blocked by the user", false, true},
		{502, "Bad Gateway", false, true},
		{429, "Too Many Requests", false, true},
	} {
		sent := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/editMessageText" {
				w.WriteHeader(tt.code)
				fmt.Fprintf(w, `{"ok":false,"description":%q}`, tt.msg)
				return
			}
			sent++
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":211}}`)
		}))
		api := Telegram{base: srv.URL + "/", client: srv.Client()}
		id, err := api.panel(t.Context(), 7, 42, "test", Rows{home})
		srv.Close()
		if tt.failed != (err != nil) || tt.send != (sent == 1) || tt.send != (id == 211) {
			t.Fatal(tt, id, err, sent)
		}
	}
}
func TestDeliveryDiagnostics(t *testing.T) {
	for _, tc := range []struct{ path, hint string }{
		{"/import/upload-url", "запрос ссылки"}, {"/private/signature", "загрузка файла"},
		{"/import/kindle-doc/send-to-kindle", "подтверждение доставки"},
	} {
		err := amazonFailure(&stk.APIError{Status: 400, Path: tc.path, Body: "secret account"})
		if !strings.Contains(err.Error(), tc.hint) || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "signature") {
			t.Fatal(err)
		}
	}
}

// Set KINDLEBOT_SAMPLE_FB2 only for an offline local test. Never send the
// sample outside this process, even when the real converter is exercised.
func TestFB2ToKindleDocs(t *testing.T) {
	bin := os.Getenv("KINDLEBOT_TOOLS")
	if bin == "" {
		t.Skip("requires fbc")
	}
	s := fixture(t)
	s.cfg.ToolDir = bin
	in := os.Getenv("KINDLEBOT_SAMPLE_FB2")
	if in == "" {
		in = filepath.Join(t.TempDir(), "123456.fb2")
		must(t, os.WriteFile(in, []byte(sampleFB), 0600))
	}
	input, err := os.Open(in)
	must(t, err)
	defer input.Close()
	st, err := input.Stat()
	must(t, err)
	id, err := s.enqueue(7, 301, Choice{}, filepath.Base(in), st.Size(), func(w io.Writer) error { _, err := io.Copy(w, input); return err })
	must(t, err)
	_, err = s.submit(7, id, Choice{Target: choice.Target, Mode: "epub"})
	must(t, err)
	j, err := s.claim()
	must(t, err)
	path, err := s.cfg.convert(t.Context(), j, s.folder(id))
	must(t, err)
	size, err := os.Stat(path)
	must(t, err)
	dir := t.TempDir()
	client, err := loadAccount(dir, fakeLogin(t, dir))
	must(t, err)
	step := 0
	client.SetHTTPClient(&http.Client{Transport: amazonTransport{roundTripFunc(func(r *http.Request) (*http.Response, error) {
		step++
		if step == 3 {
			if r.Method != "PUT" || r.URL.Host != "test.s3.amazonaws.com" || r.ContentLength != size.Size() || r.Header.Get("X-ADP-Authentication-Token") != "" {
				t.Fatal("wrong upload")
			}
			n, err := io.Copy(io.Discard, r.Body)
			must(t, err)
			if n != size.Size() {
				t.Fatal("reading metadata changed stream")
			}
			return response(200, ""), nil
		}
		if r.URL.Host != "kd.amazon.com" || r.Method != "POST" || r.Header.Get("X-ADP-Request-Digest") == "" {
			t.Fatal("wrong endpoint")
		}
		var body map[string]any
		must(t, json.NewDecoder(r.Body).Decode(&body))
		if body["clientInfo"] == nil || body["ClientInfo"] != nil {
			t.Fatal("client info")
		}
		switch step {
		case 1:
			if r.URL.Path != "/import/kindle-doc/get-device-list" {
				t.Fatal(r.URL.Path)
			}
			return response(200, `{"statusCode":0,"ownedDevices":[{"deviceName":"Reader","deviceSerialNumber":"PW12"}]}`), nil
		case 2:
			if r.URL.Path != "/import/upload-url" || body["fileSize"] != float64(size.Size()) {
				t.Fatal(r.URL.Path)
			}
			return response(200, `{"statusCode":0,"uploadUrl":"https://test.s3.amazonaws.com/book","stkToken":"token"}`), nil
		case 4:
			if r.URL.Path != "/import/kindle-doc/send-to-kindle" || body["fileSize"] != float64(size.Size()) || body["forceConvert"] != false || body["shouldExtractWebContent"] != false || body["outputFormat"] != nil || body["stkToken"] != "token" || body["archive"] != true || body["sendTimeMillis"].(float64) < float64(time.Now().Add(-time.Minute).UnixMilli()) {
				t.Fatal("unexpected fields")
			}
			m := body["documentMetadata"].(map[string]any)
			if m["inputFormat"] != "epub" || m["title"] == strings.TrimSuffix(j.Output, ".epub") || m["author"] == "Без автора" || m["author"] == "" {
				t.Fatal("missing metadata")
			}
			t.Logf("EPUB %d bytes, title %q, author %q", size.Size(), m["title"], m["author"])
			return response(200, `{"statusCode":0,"sku":"ok"}`), nil
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}})
	devices, err := client.Devices(t.Context())
	must(t, err)
	if len(devices) != 1 || devices[0].Serial != "PW12" {
		t.Fatal(devices)
	}
	must(t, sendDocument(t.Context(), client, j, path))
	if step != 4 {
		t.Fatal(step)
	}
}
