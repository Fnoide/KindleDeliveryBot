package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func convertTestFile(t *testing.T, name, mode string, data []byte) []byte {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "source"), data, 0600))
	output, e := plan(name, mode)
	must(t, e)
	c := Config{ToolDir: os.Getenv("KINDLEBOT_TOOLS"), Timeout: 120, Max: 64}
	result, e := c.convert(t.Context(), Job{Source: name, Output: output, Mode: mode}, dir)
	must(t, e)
	out, e := os.ReadFile(result)
	must(t, e)
	return out
}

func readPages(t *testing.T, data []byte, mode string) []image.Image {
	t.Helper()
	var pages []image.Image
	decode := func(r io.Reader) { img, e := jpeg.Decode(r); must(t, e); pages = append(pages, img) }
	l, ok := parseLayout(mode)
	if !ok {
		t.Fatal(mode)
	}
	if l.format == "pdf" {
		dir := "L2R"
		if l.direction == "rtl" {
			dir = "R2L"
		}
		if !bytes.Contains(data, []byte("/Direction /"+dir)) {
			t.Fatal("direction")
		}
		for _, part := range bytes.Split(data, []byte("/Filter /DCTDecode"))[1:] {
			_, img, found := bytes.Cut(part, []byte("stream\n"))
			if !found {
				t.Fatal("image")
			}
			decode(bytes.NewReader(img))
		}
		if !bytes.Contains(data, fmt.Appendf(nil, "/Count %d ", len(pages))) {
			t.Fatal("page count")
		}
	} else {
		z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		must(t, e)
		opf, e := z.Open("OEBPS/content.opf")
		must(t, e)
		xml, e := io.ReadAll(opf)
		must(t, e)
		opf.Close()
		if !strings.Contains(string(xml), `page-progression-direction="`+l.direction+`"`) || !bytes.Contains(xml, []byte("pre-paginated")) {
			t.Fatal("direction or layout")
		}
		last := -1
		for i := 1; i <= bytes.Count(xml, []byte("<itemref ")); i++ {
			pos := bytes.Index(xml, fmt.Appendf(nil, `idref="p%d"`, i))
			if pos <= last {
				t.Fatal("spine order")
			}
			last = pos
			f, e := z.Open(fmt.Sprintf("OEBPS/%d.jpg", i))
			must(t, e)
			decode(f)
			f.Close()
		}
	}
	return pages
}
func checkSpread(t *testing.T, pages []image.Image, mode string) {
	t.Helper()
	l, _ := parseLayout(mode)
	expected := map[string]int{"whole": 3, "rotate": 3, "split": 4, "both": 5}[l.spread]
	if len(pages) != expected {
		t.Fatalf("%s: %d pages, expected %d", mode, len(pages), expected)
	}
	check := func(i, x, y, level int) {
		v, _, _, _ := pages[i].At(x, y).RGBA()
		if delta := int(v>>8) - level; delta > 6 || delta < -6 {
			t.Fatalf("%s: page %d at %d,%d = %d, want %d", mode, i, x, y, v>>8, level)
		}
	}
	check(0, 160, 240, 125)
	check(expected-1, 160, 240, 255)
	if l.spread == "whole" {
		if pages[1].Bounds().Dx() != 721 {
			t.Fatal("cropped full spread")
		}
		check(1, 180, 240, 50)
		check(1, 530, 240, 200)
	}
	if l.spread == "both" || l.spread == "split" {
		a, b := 1, 2
		if l.direction == "rtl" {
			a, b = b, a
		}
		check(a, 175, 240, 50)
		check(b, 175, 240, 200)
		if pages[a].Bounds().Dx() != 360 || pages[b].Bounds().Dx() != 361 {
			t.Fatal("lost middle pixel")
		}
	}
	if l.spread == "rotate" || l.spread == "both" {
		i := expected - 2
		rect := pages[i].Bounds()
		if rect.Dy() != 1680 || rect.Dx() != 1118 {
			t.Fatal("rotated dimensions", rect)
		}
		check(i, 500, 370, 50)
		check(i, 500, 1200, 200)
		check(i, 0, 500, 0)
		check(i, rect.Dx()-1, 500, 0)
	}
}
func TestSpreadLayouts(t *testing.T) {
	f := filepath.Join(t.TempDir(), "layout.cbz")
	layoutArchive(t, f)
	data, e := os.ReadFile(f)
	must(t, e)
	for _, format := range []string{"pdf", "epub"} {
		for _, spread := range spreads {
			for _, dir := range directions {
				mode := format + "-" + spread.Data + "-" + dir.Data
				t.Run(mode, func(t *testing.T) {
					out := convertTestFile(t, "a & b.cbz", mode, data)
					checkSpread(t, readPages(t, out, mode), mode)
				})
			}
		}
	}
	// Rebuilding an illustrated EPUB as EPUB still needs the renderer.
	full := convertTestFile(t, "image.cbz", "epub-whole-ltr", data)
	for _, mode := range []string{"epub-both-rtl", "pdf-both-ltr"} {
		out := convertTestFile(t, "image.epub", mode, full)
		checkSpread(t, readPages(t, out, mode), mode)
	}
}
func TestLayoutQuestions(t *testing.T) {
	c := Config{}
	for _, name := range []string{"a.cbz", "a.cb7", "a.cbr", "a.mobi", "a.epub"} {
		for _, kind := range []string{"manga", "comic"} {
			q := c.question(name, 175, kind, "", "")
			if len(q.Spreads) < 4 || len(q.Formats) != 0 || len(q.Directions) != 0 {
				t.Fatal(q)
			}
			q = c.question(name, 175, kind, "both", "")
			dir := "ltr"
			if kind == "manga" {
				if len(q.Directions) != 2 || len(q.Formats) != 0 {
					t.Fatal(q)
				}
				dir = "rtl"
			} else if len(q.Directions) != 0 {
				t.Fatal(q)
			}
			q = c.question(name, 175, kind, "both", dir)
			if len(q.Formats) != 2 || q.Formats[0].Data != "pdf-both-"+dir || q.Formats[1].Data != "epub-both-"+dir {
				t.Fatal(q)
			}
		}
	}
	if _, e := plan("x.cbz", "epub-unknown-ltr"); e == nil {
		t.Fatal("bad mode")
	}
	if _, e := plan("x.fb2", "pdf-both-rtl"); e == nil {
		t.Fatal("bad format")
	}
}

// Minimal uncompressed PalmDB/MOBI6 fixture. References deliberately differ
// from image record order. No real book is needed for the integration test.
func legacySample(text string, images ...[]byte) []byte {
	record := make([]byte, 300)
	u16, u32 := binary.BigEndian.PutUint16, binary.BigEndian.PutUint32
	u16(record, 1)
	u32(record[4:], uint32(len(text)))
	u16(record[8:], 1)
	u16(record[10:], 4096)
	copy(record[16:], "MOBI")
	for offset, value := range map[int]uint32{20: 232, 24: 2, 28: 65001, 32: 123, 36: 6, 84: 256, 88: 4, 104: 6, 108: 2, 244: 0xffffffff} {
		u32(record[offset:], value)
	}
	for i := 40; i < 84; i += 4 {
		u32(record[i:], 0xffffffff)
	}
	copy(record[256:], "Demo")
	records := append([][]byte{record, []byte(text)}, images...)
	db := make([]byte, 80+8*len(records))
	copy(db, "Demo")
	copy(db[60:], "BOOKMOBI")
	u16(db[76:], uint16(len(records)))
	for i, r := range records {
		u32(db[78+8*i:], uint32(len(db)))
		u32(db[82+8*i:], uint32(i*2))
		db = append(db, r...)
	}
	return db
}
func TestMOBIVolume(t *testing.T) {
	bin := os.Getenv("KINDLEBOT_TOOLS")
	if bin == "" {
		t.Skip("requires Boko")
	}
	f := filepath.Join(t.TempDir(), "layout.cbz")
	layoutArchive(t, f)
	z, e := zip.OpenReader(f)
	must(t, e)
	defer z.Close()
	var images [][]byte
	for _, f := range z.File {
		file, e := f.Open()
		must(t, e)
		data, e := io.ReadAll(file)
		file.Close()
		must(t, e)
		images = append(images, data)
	}
	html := `<html><head><title>demo</title></head><body><p><img recindex="00003" /></p><mbp:pagebreak/><p><img recindex="00002" /></p><mbp:pagebreak/><p><img recindex="00001" /></p></body></html>`
	src := legacySample(html, images...)
	for _, mode := range []string{"pdf-both-ltr", "epub-both-rtl"} {
		out := convertTestFile(t, "test.mobi", mode, src)
		checkSpread(t, readPages(t, out, mode), mode)
	}
	prose := legacySample("<html><body><p>Проверка текста. Chapter 1.</p></body></html>")
	if len(readPages(t, convertTestFile(t, "test.mobi", "pdf-whole-ltr", prose), "pdf-whole-ltr")) != 1 {
		t.Fatal("no prose")
	}
	epub := convertTestFile(t, "test.mobi", "epub", src)
	dir := t.TempDir()
	input, azw := filepath.Join(dir, "input.epub"), filepath.Join(dir, "file.azw3")
	must(t, os.WriteFile(input, epub, 0600))
	c := Config{ToolDir: bin}
	must(t, c.command(t.Context(), dir, "boko", "convert", input, azw))
	kf8, e := os.ReadFile(azw)
	must(t, e)
	out := convertTestFile(t, "test.mobi", "pdf-both-rtl", kf8)
	checkSpread(t, readPages(t, out, "pdf-both-rtl"), "pdf-both-rtl")
}
