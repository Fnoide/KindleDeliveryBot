package main

import (
	"archive/zip"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

const sampleFB = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0"><description><title-info><genre>prose</genre><author><first-name>Test</first-name><last-name>Reader</last-name></author><book-title>Тестовая книга</book-title><lang>ru</lang></title-info><document-info><author><nickname>Test</nickname></author><date>2026</date><id>12345678-4321-1234-1234-123456789012</id><version>1.0</version></document-info></description><body><section><title><p>Заголовок</p></title><p>Пример текста на русском языке. KindleDeliveryBot.</p></section></body></FictionBook>`

func sampleComic(file string) error {
	f, e := os.Create(file)
	if e != nil {
		return e
	}
	defer f.Close()
	z := zip.NewWriter(f)
	img := image.NewGray(image.Rect(0, 0, 800, 600))
	for i := range img.Pix {
		img.Pix[i] = byte(20 + (i%800)/4)
	}
	img.SetGray(0, 0, color.Gray{Y: 1})
	for _, name := range []string{"10.png", "2.png"} {
		w, e := z.Create(name)
		if e != nil {
			return e
		}
		if e = png.Encode(w, img); e != nil {
			return e
		}
	}
	return z.Close()
}
func testConverter(ctx context.Context, c Config) error {
	dir, e := os.MkdirTemp(c.Root, "test-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	c.Image = "" // fail if a native converter is missing, never hide it behind Docker
	if e = os.WriteFile(filepath.Join(dir, "book.fb2"), []byte(sampleFB), 0600); e != nil {
		return e
	}
	if e = sampleComic(filepath.Join(dir, "manga.cbz")); e != nil {
		return e
	}
	for i, pair := range [][2]string{{"book.fb2", "book.epub"}, {"book.fb2", "book.azw3"}, {"book.epub", "epub.azw3"}, {"manga.cbz", "manga.epub"}, {"manga.cbz", "manga.pdf"}} {
		folder := filepath.Join(dir, fmt.Sprint(i))
		if e = os.Mkdir(folder, 0700); e != nil {
			return e
		}
		f, e := os.Create(filepath.Join(folder, "source"))
		if e != nil {
			return e
		}
		e = copyLocal(dir, pair[0], f)
		f.Close()
		if e != nil {
			return e
		}
		result, e := c.convert(ctx, Job{Source: pair[0], Output: pair[1], Mode: "manga"}, folder)
		if e != nil {
			return fmt.Errorf("%s → %s: %w", pair[0], pair[1], e)
		}
		if e = os.Rename(result, filepath.Join(dir, pair[1])); e != nil {
			return e
		}
		fmt.Println("OK", pair[0], "→", pair[1])
	}
	return nil
}
