package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benoitkugler/pdf/reader"
)

func testCover(t *testing.T) []byte {
	t.Helper()
	var src bytes.Buffer
	im := image.NewNRGBA(image.Rect(0, 0, 180, 120))
	im.Set(0, 0, color.Black)
	must(t, png.Encode(&src, im))
	data, err := normalizeCover(src.Bytes())
	must(t, err)
	return data
}

func TestCoverPNGAndMetadata(t *testing.T) {
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"front.xhtml":  `<html><body><svg preserveAspectRatio="xMidYMid slice"><image xlink:href="images/c.png"/></svg></body></html>`,
		"images/c.png": "replaced",
	} {
		f, e := writer.Create(name)
		must(t, e)
		_, e = io.WriteString(f, body)
		must(t, e)
	}
	must(t, writer.Close())
	z, e := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	must(t, e)
	p := publication{files: map[string]*zip.File{}, remaining: mib}
	for _, f := range z.File {
		p.files[f.Name] = f
	}
	for _, version := range []string{"2.0", "3.0"} {
		opf := []byte(`<opf:package xmlns:opf="http://www.idpf.org/2007/opf" version="` + version + `"><opf:metadata><opf:meta name="cover" content="image"/></opf:metadata><opf:manifest><opf:item id="page" href="front.xhtml" media-type="application/xhtml+xml"/><opf:item id="image" href="images/c.png" media-type="image/png"/></opf:manifest><opf:spine><opf:itemref idref="page"/></opf:spine></opf:package>`)
		changes, e := p.coverChanges("content.opf", opf, testCover(t))
		must(t, e)
		if !bytes.Contains(changes["front.xhtml"], []byte("xMidYMid meet")) {
			t.Fatal("cropped image")
		}
		_, e = png.Decode(bytes.NewReader(changes["images/c.png"]))
		must(t, e)
		var pkg coverPackage
		must(t, xml.Unmarshal(changes["content.opf"], &pkg))
		if len(pkg.Spine) != 1 || len(pkg.Items) != 2 || (pkg.Items[1].Props == "cover-image") != (version == "3.0") {
			t.Fatal(pkg)
		}
	}
}
func TestCoverValidation(t *testing.T) {
	if _, err := normalizeCover([]byte("not an image")); err == nil {
		t.Fatal("bad header")
	}
	if _, err := normalizeCover(make([]byte, maxCover+1)); err == nil {
		t.Fatal("large payload")
	}
	var src bytes.Buffer
	must(t, png.Encode(&src, image.NewGray(image.Rect(0, 0, 4001, 3000))))
	if _, err := normalizeCover(src.Bytes()); err == nil {
		t.Fatal("large image")
	}
	src.Reset()
	must(t, png.Encode(&src, image.NewNRGBA(image.Rect(0, 0, 1600, 3200))))
	b, e := normalizeCover(src.Bytes())
	must(t, e)
	img, e := jpeg.Decode(bytes.NewReader(b))
	must(t, e)
	r, _, _, _ := img.At(50, 50).RGBA()
	if r < 65000 || img.Bounds() != image.Rect(0, 0, 840, 1680) {
		t.Fatal("incorrect background or dimensions", img.Bounds())
	}
}
func TestCoverDraft(t *testing.T) {
	s := fixture(t)
	id, e := s.enqueue(7, 101, Choice{}, "a.epub", 4, fill)
	must(t, e)
	x := Choice{Target: choice.Target, Mode: "cover"}
	if _, err := s.submit(7, id, x); err == nil {
		t.Fatal("no image")
	}
	img := testCover(t)
	if s.setCover(8, id, img) == nil {
		t.Fatal("wrong owner")
	}
	must(t, s.setCover(7, id, img))
	must(t, s.recover())
	ok, e := s.hasCover(7, id)
	must(t, e)
	if !ok {
		t.Fatal("missing cover")
	}
	s.cfg.Queue = 1
	if s.setCover(7, id, make([]byte, mib)) == nil {
		t.Fatal("quota")
	}
	_, e = s.submit(7, id, x)
	must(t, e)
	if s.setCover(7, id, nil) == nil {
		t.Fatal("edited after submit")
	}
	j, e := s.claim()
	must(t, e)
	if !bytes.Equal(j.Cover, img) {
		t.Fatal("bad replacement")
	}
	must(t, s.finish(j, "failed", "", 0))
	must(t, s.change(7, id, false))
	j, e = s.claim()
	must(t, e)
	if !bytes.Equal(j.Cover, img) {
		t.Fatal("missing cover on retry")
	}
	must(t, s.finish(j, "accepted", "", 0))
	for i, op := range []string{"keep", "cancel"} {
		id, e = s.enqueue(7, 102+int64(i), Choice{}, "a.epub", 4, fill)
		must(t, e)
		must(t, s.setCover(7, id, img))
		if op == "cancel" {
			must(t, s.change(7, id, true))
		} else {
			x.Mode = op
			_, e = s.submit(7, id, x)
			must(t, e)
			j, e = s.claim()
			must(t, e)
			if len(j.Cover) > 0 {
				t.Fatal("original changed")
			}
		}
	}
	var n int
	must(t, s.QueryRow("SELECT count(*) FROM job_covers").Scan(&n))
	if n != 0 {
		t.Fatal("cover leaked")
	}
}
func TestTelegramCover(t *testing.T) {
	s := fixture(t)
	img := testCover(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/getFile":
			var request map[string]string
			if json.NewDecoder(r.Body).Decode(&request) != nil || request["file_id"] != "big" {
				t.Error("wrong photo")
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"file_path":"download","file_size":%d}}`, len(img))
		case "/download":
			w.Write(img)
		case "/editMessageText", "/answerCallbackQuery":
			io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	b := &Bot{s, &Telegram{srv.URL + "/", srv.URL + "/", "", srv.Client()}}
	id, e := s.enqueue(7, 51, Choice{}, "a.fb2", 4, fill)
	must(t, e)
	c := chat{Bot: b, ctx: t.Context(), uid: 7, p: Prefs{Panel: 123, Draft: id, Kind: "book"}}
	body, buttons, e := c.devices("epub")
	must(t, e)
	must(t, c.present(body, buttons))
	update := func(raw string) Prefs {
		var u Update
		must(t, json.Unmarshal([]byte(raw), &u))
		must(t, b.handle(t.Context(), u))
		p, e := s.prefs(7)
		must(t, e)
		if p.Draft != id || p.Panel != 123 {
			t.Fatal(p)
		}
		return p
	}
	click := func(k string) Prefs {
		p, e := s.prefs(7)
		must(t, e)
		return update(fmt.Sprintf(`{"callback_query":{"data":"%s:%s","from":{"id":7},"message":{"message_id":123,"chat":{"type":"private","id":7}}}}`, k, p.Nonce))
	}
	if !click("cover").WaitCover {
		t.Fatal("prompt missing")
	}
	p := update(`{"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"document":{"file_id":"too-large","file_size":20000000}}}`)
	if !p.WaitCover || !strings.Contains(p.Text, "8 МиБ") {
		t.Fatal(p)
	}
	p = update(`{"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"photo":[{"file_id":"big","width":180,"height":120},{"file_id":"small","width":30,"height":20}]}}`)
	if p.WaitCover || !strings.Contains(p.Text, "Обложка · своя") {
		t.Fatal(p)
	}
	click("cover")
	p = click("coverback")
	if !strings.Contains(p.Text, "Обложка · своя") {
		t.Fatal(p)
	}
	click("uncover")
	if have, _ := s.hasCover(7, id); have {
		t.Fatal("not removed")
	}
	click("cover")
	p = update(fmt.Sprintf(`{"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"document":{"file_id":"big","file_name":"cover.jpg","file_size":%d}}}`, len(img)))
	if p.WaitCover || !strings.Contains(p.Text, "Обложка · своя") {
		t.Fatal(p)
	}
}

func coveredBook(t *testing.T, name, mode string, data, img []byte) []byte {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "source"), data, 0600))
	output, e := plan(name, mode)
	must(t, e)
	cfg := Config{ToolDir: os.Getenv("KINDLEBOT_TOOLS"), Timeout: 120, Max: 64}
	result, e := cfg.convert(t.Context(), Job{Source: name, Output: output, Mode: mode, Cover: img}, dir)
	must(t, e)
	out, e := os.ReadFile(result)
	must(t, e)
	src, e := os.ReadFile(filepath.Join(dir, "source"))
	must(t, e)
	if !bytes.Equal(src, data) {
		t.Fatal("source changed")
	}
	return out
}
func TestCoverVolumes(t *testing.T) {
	f := filepath.Join(t.TempDir(), "layout.cbz")
	layoutArchive(t, f)
	data, e := os.ReadFile(f)
	must(t, e)
	img := testCover(t)
	for _, mode := range []string{"epub-both-rtl", "pdf-both-rtl"} {
		out := coveredBook(t, "a.cbz", mode, data, img)
		pages := readPages(t, out, mode)
		if len(pages) != 6 || pages[0].Bounds().Dx() != 180 {
			t.Fatal(mode, len(pages))
		}
		checkSpread(t, pages[1:], mode)
	}
	pdf := convertTestFile(t, "a.cbz", "pdf-whole-ltr", data)
	for mode, count := range map[string]int{"cover": 4, "pdf-both-ltr": 6} {
		out := coveredBook(t, "a.pdf", mode, pdf, img)
		doc, _, e := reader.ParsePDFReader(bytes.NewReader(out), reader.Options{})
		must(t, e)
		pages := doc.Catalog.Pages.Flatten()
		if len(pages) != count || pages[0].MediaBox.Urx != 180 || pages[1].MediaBox.Urx != 360 {
			t.Fatal(mode, len(pages))
		}
	}
}
func TestCoverEPUB(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	write := func(name, content string) {
		w, err := z.Create(name)
		must(t, err)
		_, err = io.WriteString(w, content)
		must(t, err)
	}
	write("mimetype", "application/epub+zip")
	write("META-INF/container.xml", `<container><rootfiles><rootfile full-path="Book/main.opf"/></rootfiles></container>`)
	write("Book/main.opf", `<package version="3.0" unique-identifier="uid"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="uid">a&amp;b</dc:identifier><dc:title>Demo</dc:title></metadata><manifest><item id="c" href="chapter.xhtml" media-type="application/xhtml+xml"/><item id="n" href="toc.ncx" media-type="application/x-dtbncx+xml"/></manifest><spine><itemref idref="c"/></spine></package>`)
	write("Book/toc.ncx", `<ncx><head><meta name="dtb:uid" content=""/></head></ncx>`)
	const chapter = `<html><head><title>Hi</title></head><body>Keep me</body></html>`
	write("Book/chapter.xhtml", chapter)
	must(t, z.Close())
	img := testCover(t)
	book := buf.Bytes()
	for i := 0; i < 2; i++ {
		book = coveredBook(t, "book.epub", "cover", book, img)
		r, e := zip.NewReader(bytes.NewReader(book), int64(len(book)))
		must(t, e)
		read := func(name string) []byte {
			f, e := r.Open(name)
			must(t, e)
			defer f.Close()
			b, e := io.ReadAll(f)
			must(t, e)
			return b
		}
		var pkg coverPackage
		must(t, xml.Unmarshal(read("Book/main.opf"), &pkg))
		if len(pkg.Spine) != 2 || len(pkg.Items) != 4 || pkg.Spine[1].Ref != "c" || len(pkg.Meta) != 1 || pkg.Meta[0].Content != pkg.Items[2].ID || pkg.Items[2].Props != "cover-image" {
			t.Fatal(pkg)
		}
		if !bytes.Equal(read("Book/"+pkg.Items[2].Href), img) || string(read("Book/chapter.xhtml")) != chapter {
			t.Fatal("lost content")
		}
		if !bytes.Contains(read("Book/toc.ncx"), []byte("a&amp;b")) {
			t.Fatal("empty NCX uid")
		}
		img, e = normalizeCover(img)
		must(t, e)
	}
}
func TestCoverFB2(t *testing.T) {
	if os.Getenv("KINDLEBOT_TOOLS") == "" {
		t.Skip("requires fbc")
	}
	data := []byte(sampleFB)
	img := testCover(t)
	out := coveredBook(t, "novel.fb2", "epub", data, img)
	z, e := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	must(t, e)
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, ".jpg") {
			r, e := f.Open()
			must(t, e)
			b, e := io.ReadAll(r)
			r.Close()
			must(t, e)
			if bytes.Equal(b, img) {
				return
			}
		}
	}
	t.Fatal("cover missing")
}
