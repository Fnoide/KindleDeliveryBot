package main

import (
	"archive/zip"
	"fmt"
	"hash/crc32"
	"html"
	"image"
	"image/jpeg"
	"io"
	"time"
)

// Stream JPEGs into the archive as they are rendered. Only the ZIP directory
// and the page count are retained. The spine follows the exact PDF sequence.
type fixedEPUB struct {
	z          *zip.Writer
	title, dir string
	count      int
}

func newFixedEPUB(w io.Writer, title, dir string) (*fixedEPUB, error) {
	b := &fixedEPUB{z: zip.NewWriter(w), title: html.EscapeString(title), dir: dir}
	data := []byte("application/epub+zip")
	dst, err := b.z.CreateRaw(&zip.FileHeader{Name: "mimetype", Method: zip.Store, CRC32: crc32.ChecksumIEEE(data), CompressedSize64: uint64(len(data)), UncompressedSize64: uint64(len(data)), ReaderVersion: 10})
	if err != nil {
		return nil, err
	}
	if _, err = dst.Write(data); err != nil {
		return nil, err
	}
	err = b.text("META-INF/container.xml", `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	return b, err
}
func (b *fixedEPUB) text(name, s string) error {
	w, err := b.z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, s)
	return err
}
func (b *fixedEPUB) add(gray *image.Gray) error {
	b.count++
	n := b.count
	w, h := gray.Bounds().Dx(), gray.Bounds().Dy()
	img, err := b.z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("OEBPS/%d.jpg", n), Method: zip.Store})
	if err != nil {
		return err
	}
	if err = jpeg.Encode(img, gray, &jpeg.Options{Quality: 88}); err != nil {
		return err
	}
	return b.text(fmt.Sprintf("OEBPS/%d.xhtml", n), fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xml:lang="ru" lang="ru"><head>
<title>Страница %d</title><meta name="viewport" content="width=%d,height=%d"/>
<style>html,body{margin:0;padding:0;width:100%%;height:100%%}img{display:block;width:100%%;height:100%%;object-fit:contain}</style>
</head><body><img src="%d.jpg" alt="Страница %d"/></body></html>`, n, w, h, n, n))
}
func (b *fixedEPUB) finish() error {
	if err := b.text("OEBPS/nav.xhtml", `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="ru" lang="ru">
<head><title>Содержание</title></head><body><nav epub:type="toc"><h1>Содержание</h1><ol><li><a href="1.xhtml">`+b.title+`</a></li></ol></nav></body></html>`); err != nil {
		return err
	}
	w, err := b.z.Create("OEBPS/content.opf")
	if err != nil {
		return err
	}
	write := func(format string, vals ...any) {
		if err == nil {
			_, err = fmt.Fprintf(w, format, vals...)
		}
	}
	write(`<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">urn:kindlebot:%s</dc:identifier><dc:title>%s</dc:title><dc:language>und</dc:language>
<meta property="dcterms:modified">%s</meta>
<meta property="rendition:layout">pre-paginated</meta><meta property="rendition:spread">none</meta>
</metadata><manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>`, nonce(), b.title, time.Now().UTC().Format(time.RFC3339))
	for i := 1; i <= b.count; i++ {
		extra := ""
		if i == 1 {
			extra = ` properties="cover-image"`
		}
		write(`<item id="p%d" href="%d.xhtml" media-type="application/xhtml+xml"/><item id="i%d" href="%d.jpg" media-type="image/jpeg"%s/>`, i, i, i, i, extra)
	}
	write(`</manifest><spine page-progression-direction="%s">`, b.dir)
	for i := 1; i <= b.count; i++ {
		write(`<itemref idref="p%d"/>`, i)
	}
	write("</spine></package>")
	if err != nil {
		return err
	}
	return b.z.Close()
}
