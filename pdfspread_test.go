package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/benoitkugler/pdf/model"
	"github.com/benoitkugler/pdf/reader"
)

func TestPDFViews(t *testing.T) {
	for _, angle := range []int{0, 90, 180, 270} {
		for _, dir := range []string{"ltr", "rtl"} {
			box := model.Rectangle{Llx: 4, Lly: 6, Urx: 804, Ury: 606}
			if angle == 90 || angle == 270 {
				box.Urx = 604
				box.Ury = 806
			}
			page := model.PageObject{MediaBox: &box, Rotate: model.NewRotation(angle)}
			views, e := pdfViews(page, scanLayout{"pdf", "both", dir})
			must(t, e)
			if len(views) != 3 {
				t.Fatal(angle, dir)
			}
			left := views[0].(*model.PageObject).CropBox
			right := views[1].(*model.PageObject).CropBox
			if dir == "rtl" {
				left, right = right, left
			}
			switch angle {
			case 0:
				if left.Urx != 404 || right.Llx != 404 {
					t.Fatal(angle, dir)
				}
			case 90:
				if left.Ury != 406 || right.Lly != 406 {
					t.Fatal(angle, dir)
				}
			case 180:
				if left.Llx != 404 || right.Urx != 404 {
					t.Fatal(angle, dir)
				}
			case 270:
				if left.Lly != 406 || right.Ury != 406 {
					t.Fatal(angle, dir)
				}
			}
			entire := views[2].(*model.PageObject)
			if entire.Rotate.Degrees() != (angle+90)%360 || *entire.CropBox != box {
				t.Fatal("rotation")
			}
		}
	}
}
func TestPDFRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	layoutArchive(t, path)
	archive, e := os.ReadFile(path)
	must(t, e)
	original := convertTestFile(t, "a.cbz", "pdf-whole-ltr", archive)
	out := convertTestFile(t, "a.pdf", "pdf-both-rtl", original)
	doc, _, e := reader.ParsePDFReader(bytes.NewReader(out), reader.Options{})
	must(t, e)
	pages := doc.Catalog.Pages.Flatten()
	if len(pages) != 5 || pages[1].MediaBox.Llx != 360.5 || pages[2].MediaBox.Urx != 360.5 || pages[3].Rotate.Degrees() != 90 {
		t.Fatal("invalid layout")
	}
	if n := bytes.Count(out, []byte("/DCTDecode")); n != 3 {
		t.Fatalf("images duplicated: %d", n)
	}
	if _, e := plan("a.pdf", "epub-both-rtl"); e == nil {
		t.Fatal("unavailable conversion")
	}
}
