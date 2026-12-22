package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func layoutArchive(t *testing.T, path string) {
	t.Helper()
	file, e := os.Create(path)
	must(t, e)
	z := zip.NewWriter(file)
	// Intentionally unsorted, with a portrait cover, an odd-width spread
	// and a blank page. Distinct grayscale values identify each half.
	for _, p := range []struct {
		name        string
		width       int
		left, right uint8
	}{
		{"10.png", 360, 255, 255}, {"2.png", 721, 50, 200}, {"1.png", 360, 125, 125},
	} {
		im := image.NewGray(image.Rect(0, 0, p.width, 480))
		for y := 0; y < 480; y++ {
			for x := 0; x < p.width; x++ {
				v := p.left
				if x >= p.width/2 {
					v = p.right
				}
				if p.left != 255 && (x%360 < 5 || x%360 > 354 || y < 5 || y > 474) {
					v = 0
				}
				im.SetGray(x, y, color.Gray{Y: v})
			}
		}
		w, e := z.Create(p.name)
		must(t, e)
		must(t, png.Encode(w, im))
	}
	must(t, z.Close())
	must(t, file.Close())
}
func TestLayouts(t *testing.T) {
	base := t.TempDir()
	if dir := os.Getenv("KINDLEBOT_TEST_OUTPUT"); dir != "" {
		base = dir
	}
	for _, mode := range []string{"auto", "manga", "comic", "epub", "mangaepub"} {
		t.Run(mode, func(t *testing.T) {
			c := Config{ToolDir: os.Getenv("KINDLEBOT_TOOLS"), Timeout: 120, Max: 20}
			name, err := plan("layout.cbz", mode)
			must(t, err)
			ext := extension(name)
			if ext == "epub" && c.ToolDir == "" {
				t.Skip("set KINDLEBOT_TOOLS")
			}
			dir := t.TempDir()
			layoutArchive(t, filepath.Join(dir, "source"))
			out, e := c.convert(t.Context(), Job{Source: "layout.cbz", Mode: mode, Output: name}, dir)
			must(t, e)
			data, e := os.ReadFile(out)
			must(t, e)
			must(t, os.WriteFile(filepath.Join(base, mode+"."+ext), data, 0600))
			count := 4
			if mode == "auto" {
				count = 3
			}
			if ext == "pdf" {
				if !bytes.Contains(data, fmt.Appendf(nil, "/Count %d ", count)) {
					t.Fatal("unexpected PDF page count")
				}
			} else {
				z, e := zip.OpenReader(out)
				must(t, e)
				defer z.Close()
				dir := "ltr"
				levels := []uint8{125, 50, 200, 255}
				if mode == "mangaepub" {
					dir = "rtl"
					levels[1], levels[2] = levels[2], levels[1]
				}
				opf, err := z.Open("OEBPS/content.opf")
				must(t, err)
				xml, err := io.ReadAll(opf)
				must(t, err)
				opf.Close()
				if !strings.Contains(string(xml), `page-progression-direction="`+dir+`"`) || !bytes.Contains(xml, []byte("pre-paginated")) || bytes.Count(xml, []byte("<itemref ")) != count {
					t.Fatal("EPUB layout or page count")
				}
				last := -1
				for i, stem := range []string{"0_p0", "1_p1", "1_p2", "2_p0"} {
					index := strings.Index(string(xml), `idref="page_`+stem+`"`)
					if index <= last {
						t.Fatal("spine order", stem)
					}
					last = index
					f, e := z.Open("OEBPS/Images/img_" + stem + ".jpeg")
					must(t, e)
					img, e := jpeg.Decode(f)
					must(t, e)
					f.Close()
					b := img.Bounds()
					value, _, _, _ := img.At(b.Dx()/2, b.Dy()/2).RGBA()
					if diff := int(value>>8) - int(levels[i]); diff < -4 || diff > 4 {
						t.Fatal("wrong half", stem, value)
					}
					if b.Dy() != 480 || b.Dx() != 360 && b.Dx() != 361 {
						t.Fatal("unexpected crop", stem, b)
					}
				}
			}
		})
	}
}
