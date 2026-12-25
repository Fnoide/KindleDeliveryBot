package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveOpenLibrary(t *testing.T) {
	if os.Getenv("KINDLEBOT_LIVE_COVERS") != "1" {
		t.Skip("opt-in external catalogue check")
	}
	q := coverQuery{Title: "Мастер и Маргарита", Author: "Булгаков"}
	res, err := catalog.search(t.Context(), q)
	must(t, err)
	t.Log(res.Work, len(res.Hits))
	must(t, catalog.editions(t.Context(), &res))
	if len(res.Hits) < 2 {
		t.Fatal("missing editions")
	}
	var img []byte
	for _, h := range res.Hits[:min(3, len(res.Hits))] {
		img, err = catalog.download(t.Context(), h.key())
		if err == nil {
			break
		}
	}
	must(t, err)
	t.Logf("%d unique covers, JPEG %d bytes", len(res.Hits), len(img))
}

const catalogFB2 = `<FictionBook><description><title-info><author><first-name>Лев</first-name><last-name>Толстой</last-name></author><book-title>Война и мир</book-title></title-info><publish-info><isbn>978-0-14-044793-4</isbn></publish-info></description><body/>`

func TestSuggestQuery(t *testing.T) {
	file := filepath.Join(t.TempDir(), "source")
	q := coverQuery{"Война и мир", "Лев Толстой", "9780140447934"}
	must(t, os.WriteFile(file, []byte(catalogFB2), 0600))
	if got := suggestQuery(file, "123.fb2"); got != q {
		t.Fatal(got)
	}
	write := func(files map[string]string) {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for name, content := range files {
			w, e := z.Create(name)
			must(t, e)
			_, e = io.WriteString(w, content)
			must(t, e)
		}
		must(t, z.Close())
		must(t, os.WriteFile(file, buf.Bytes(), 0600))
	}
	write(map[string]string{"data/t.FB2": catalogFB2})
	for _, name := range []string{"123.fb2.zip", "test.fbz"} {
		if got := suggestQuery(file, name); got != q {
			t.Fatal(got)
		}
	}
	write(map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="package.opf"/></rootfiles></container>`, "package.opf": `<package><metadata><dc:title>Война и мир</dc:title><dc:creator>Лев Толстой</dc:creator><dc:identifier>urn:isbn:9780140447934</dc:identifier></metadata></package>`})
	if got := suggestQuery(file, "name.epub"); got != q {
		t.Fatal(got)
	}
	if got := suggestQuery(file, "123.pdf"); got.label() != "" {
		t.Fatal(got)
	}
	if got := suggestQuery(file, "Мой_том.mobi"); got.Title != "Мой том" {
		t.Fatal(got)
	}
	if parseQuery("  Война и мир  | Лев Толстой ").Author != q.Author || parseQuery("978-0-14-044793-4").ISBN != q.ISBN {
		t.Fatal("edited query")
	}
}

func mockLibrary(t *testing.T) {
	t.Helper()
	prev := catalog
	img := testCover(t)
	catalog = &library{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Body != nil || r.URL.Scheme != "https" {
			t.Errorf("unexpected request %v", r)
		}
		switch r.URL.Host + r.URL.Path {
		case "openlibrary.org/search.json":
			q := r.URL.Query()
			if q.Get("title") != "Война и мир" || q.Get("author") != "Лев Толстой" || q.Has("isbn") {
				t.Error(q)
			}
			return response(200, `{"docs":[{"key":"/works/OL5W","title":"Other","cover_i":27},{"key":"/works/OL2W","title":"Война и мир","cover_i":31,"author_name":["Лев Толстой"],"editions":{"numFound":7,"docs":[{"title":"Война и мир","cover_i":31}]}},{"key":"/works/OL1W","title":"Война и мир","cover_i":31}]}`), nil
		case "openlibrary.org/works/OL2W.json":
			return response(200, `{"covers":[31,-2,32,32,0]}`), nil
		case "covers.openlibrary.org/b/id/32-L.jpg":
			return response(200, string(img)), nil
		case "itunes.apple.com/search":
			if r.URL.Query().Get("term") == "Дюна Герберт" {
				return response(200, appleReply), nil
			}
			return response(200, `{"results":[]}`), nil
		case "is1-ssl.mzstatic.com/image/thumb/Publication/a.jpg/1200x1200bb.jpg":
			return response(200, string(img)), nil
		case "www.wikidata.org/w/api.php":
			return response(200, `{"search":[]}`), nil
		default:
			return response(404, ""), nil
		}
	})}}
	t.Cleanup(func() { catalog = prev })
}
func TestGallery(t *testing.T) {
	mockLibrary(t)
	s := fixture(t)
	id, e := s.enqueue(7, 51, Choice{}, "123.fb2", int64(len(catalogFB2)), func(w io.Writer) error { _, err := io.WriteString(w, catalogFB2); return err })
	must(t, e)
	c := chat{Bot: &Bot{s, nil}, ctx: t.Context(), uid: 7, p: Prefs{Panel: 123, Draft: id, Kind: "book"}}
	_, _, e = c.devices("epub")
	must(t, e)
	_, rows, e := c.click("lookup:" + c.p.Nonce)
	must(t, e)
	_, img := rows.keyboard()
	if img != coverURL(31, "M") || len(c.p.Gallery.Hits) != 2 {
		t.Fatal(c.p.Gallery)
	}
	old := c.p.Nonce
	text, _, e := c.click("pickcover:" + old)
	must(t, e)
	if !strings.Contains(text, errImage.Error()) {
		t.Fatal(text)
	}
	if _, _, e = c.click("browse:" + old + ":1"); e != stale {
		t.Fatal(e)
	}
	_, rows, e = c.click("browse:" + c.p.Nonce + ":1")
	must(t, e)
	_, img = rows.keyboard()
	if img != coverURL(32, "M") {
		t.Fatal(img)
	}
	_, _, e = c.click("pickcover:" + c.p.Nonce)
	must(t, e)
	if ok, _ := s.hasCover(7, id); !ok || c.p.Gallery != nil {
		t.Fatal("cover not selected")
	}
	if _, err := catalog.search(t.Context(), coverQuery{}); err != errQuery {
		t.Fatal(err)
	}
	if catalog.editions(t.Context(), &coverResults{Work: "/works/../secret"}) == nil {
		t.Fatal("invalid work")
	}
	for _, link := range []string{"https://archive.org.test/path", "http://archive.org/path", "https://user@openlibrary.org", "https://127.0.0.1"} {
		u, _ := url.Parse(link)
		if catalogRedirect(&http.Request{URL: u}, nil) == nil {
			t.Fatal(link)
		}
	}
}

func TestGalleryPreviewFallback(t *testing.T) {
	calls := 0
	api := Telegram{base: "https://telegram.invalid/", client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var args struct {
			Rich    *struct{ HTML string } `json:"rich_message"`
			Preview *struct{ URL string }  `json:"link_preview_options"`
		}
		must(t, json.NewDecoder(r.Body).Decode(&args))
		if r.URL.Path != "/editMessageText" {
			t.Fatal(r.URL.Path)
		}
		if calls == 1 {
			if args.Rich == nil || !strings.Contains(args.Rich.HTML, "&lt;title&gt;") {
				t.Fatal("missing rich message")
			}
			return response(400, `{"ok":false,"description":"Bad Request: message text is empty"}`), nil
		}
		if args.Preview == nil || args.Preview.URL != coverURL(32, "M") {
			t.Fatal("missing preview")
		}
		return response(200, `{"ok":true,"result":true}`), nil
	})}}
	id, e := api.panel(t.Context(), 7, 123, "<title>", Rows{{{"show", "preview:32"}}})
	must(t, e)
	if id != 123 || calls != 2 {
		t.Fatal(id, calls)
	}
}

func TestGallerySourceChoice(t *testing.T) {
	mockLibrary(t)
	s := fixture(t)
	id, e := s.enqueue(7, 51, Choice{}, "123.fb2", int64(len(catalogFB2)), func(w io.Writer) error { _, err := io.WriteString(w, catalogFB2); return err })
	must(t, e)
	c := chat{Bot: &Bot{s, nil}, ctx: t.Context(), uid: 7, p: Prefs{Panel: 123, Draft: id, Kind: "book"}}
	_, _, e = c.devices("epub")
	must(t, e)
	_, _, e = c.click("lookup:" + c.p.Nonce)
	must(t, e)
	prev := c.p.Nonce
	text, _, e := c.click("catalog:" + prev + ":apple")
	must(t, e)
	if !strings.Contains(text, "Apple Books") || c.p.Gallery.Source != "apple" || len(c.p.Gallery.Hits) != 0 {
		t.Fatal(text)
	}
	if _, _, e = c.click("catalog:" + prev + ":ol"); e != stale {
		t.Fatal("stale choice accepted")
	}
	text, rows, e := c.coverAction("requery", "Дюна | Герберт")
	must(t, e)
	keys, thumb := rows.keyboard()
	if !strings.Contains(text, "Apple Books") || thumb != imageURL(testAppleRef, false) || keys[0][1]["url"] != imageURL(testAppleRef, true) {
		t.Fatal(text, keys)
	}
	for _, row := range keys {
		for _, button := range row {
			if data, ok := button["callback_data"].(string); ok && (len(data) > 64 || strings.Contains(data, "mzstatic")) {
				t.Fatal(data)
			}
		}
	}
	must(t, c.save(c.uid, c.p))
	c.p, e = c.prefs(c.uid)
	must(t, e)
	_, _, e = c.click("pickcover:" + c.p.Nonce)
	must(t, e)
	if yes, _ := c.hasCover(c.uid, id); !yes || c.p.Gallery != nil {
		t.Fatal("persisted choice not applied")
	}
}
