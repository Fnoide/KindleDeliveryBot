package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Never extract an archive-supplied path. Keep only page names and disk paths.
type pageFile struct{ key, file string }

var numbers = regexp.MustCompile(`[0-9]+`)

func pageKey(s string) string {
	return numbers.ReplaceAllStringFunc(strings.ToLower(s), func(n string) string { return fmt.Sprintf("%024s", strings.TrimLeft(n, "0")) })
}
func unpackPages(input, dir, ext string, limit int64) ([]pageFile, error) {
	var pages []pageFile
	save := func(name string, r io.Reader) error {
		suffix := extension(name)
		if !in(suffix, "jpeg jpg png webp tiff tif") || strings.Contains(name, "__MACOSX/") || strings.HasPrefix(filepath.Base(name), ".") {
			return nil
		}
		if len(pages) >= 6000 || len(name) > 2048 {
			return errors.New("слишком много страниц")
		}
		p := filepath.Join(dir, fmt.Sprintf("page-%06d.%s", len(pages), suffix))
		f, e := os.Create(p)
		if e != nil {
			return e
		}
		n, e := io.Copy(&bounded{f, min(limit, 64*mib)}, r)
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		limit -= n
		f, e = os.Open(p)
		if e != nil {
			return e
		}
		cfg, _, e := image.DecodeConfig(f)
		f.Close()
		if e != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return errPages
		}
		if cfg.Width > 32000 || cfg.Height > 32000 || int64(cfg.Width)*int64(cfg.Height) > 24000000 {
			return errResolution
		}
		pages = append(pages, pageFile{pageKey(name), p})
		return nil
	}
	switch ext {
	case "cbz":
		z, e := zip.OpenReader(input)
		if e != nil {
			return nil, e
		}
		defer z.Close()
		for _, p := range z.File {
			if p.FileInfo().IsDir() {
				continue
			}
			r, e := p.Open()
			if e != nil {
				return nil, e
			}
			e = save(p.Name, r)
			r.Close()
			if e != nil {
				return nil, e
			}
		}
	case "cb7":
		z, e := sevenzip.OpenReader(input)
		if e != nil {
			return nil, e
		}
		defer z.Close()
		for _, p := range z.File {
			if p.FileInfo().IsDir() {
				continue
			}
			r, e := p.Open()
			if e != nil {
				return nil, e
			}
			e = save(p.Name, r)
			r.Close()
			if e != nil {
				return nil, e
			}
		}
	case "cbr":
		f, e := os.Open(input)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		r, e := rardecode.NewReader(f, rardecode.MaxDictionarySize(64*mib))
		if e != nil {
			return nil, e
		}
		for {
			h, e := r.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, e
			}
			if h.IsDir {
				continue
			}
			if e = save(h.Name, r); e != nil {
				return nil, e
			}
		}
	}
	if len(pages) == 0 {
		return nil, errors.New("нет поддерживаемых страниц")
	}
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].key < pages[j].key })
	return pages, nil
}
func makeCBZ(pages []pageFile, w io.Writer) error {
	z := zip.NewWriter(w)
	for i, p := range pages {
		name := fmt.Sprintf("%05d%s", i+1, filepath.Ext(p.file))
		dst, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if e != nil {
			return e
		}
		f, e := os.Open(p.file)
		if e != nil {
			return e
		}
		_, e = io.Copy(dst, f)
		f.Close()
		if e != nil {
			return e
		}
	}
	return z.Close()
}

// Minimal PDF 1.4 with one JPEG stream per page. Only object offsets survive
// between pages. Filenames and metadata are never inserted into PDF syntax.
type pdfBook struct {
	out     *bounded
	size    int64
	offsets []int64
	err     error
}

func (p *pdfBook) write(b []byte) {
	if p.err == nil {
		_, p.err = p.out.Write(b)
	}
}
func (p *pdfBook) print(format string, args ...any) { p.write(fmt.Appendf(nil, format, args...)) }
func (p *pdfBook) object(n int) {
	for len(p.offsets) <= n {
		p.offsets = append(p.offsets, 0)
	}
	p.offsets[n] = p.size - p.out.left
	p.print("%d 0 obj\n", n)
}
func fitPage(src image.Image, rect image.Rectangle, rotate bool) *image.Gray {
	width, height := rect.Dx(), rect.Dy()
	ratio := min(1.0, 1264.0/float64(width), 1680.0/float64(height))
	if rotate {
		ratio = min(1680.0/float64(width), 1264.0/float64(height))
	}
	width = max(1, int(float64(width)*ratio+0.5))
	height = max(1, int(float64(height)*ratio+0.5))
	gray := image.NewGray(image.Rect(0, 0, width, height))
	draw.Draw(gray, gray.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(gray, gray.Bounds(), src, rect, draw.Over, nil)
	if !rotate {
		return gray
	}
	// Rotate after scaling. This bounds both rotation buffers to screen size.
	out := image.NewGray(image.Rect(0, 0, height, width))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			out.Pix[x*out.Stride+height-y-1] = gray.Pix[y*gray.Stride+x]
		}
	}
	return out
}
func (p *pdfBook) add(gray *image.Gray) error {
	width, height := gray.Bounds().Dx(), gray.Bounds().Dy()
	var buf bytes.Buffer
	if e := jpeg.Encode(&buf, gray, &jpeg.Options{Quality: 88}); e != nil {
		return e
	}
	n := len(p.offsets)
	p.object(n)
	p.print("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im %d 0 R >> >> /Contents %d 0 R >>\nendobj\n", width, height, n+1, n+2)
	p.object(n + 1)
	p.print("<< /Type /XObject /Subtype /Image /ColorSpace /DeviceGray /BitsPerComponent 8 /Width %d /Height %d /Filter /DCTDecode /Length %d >>\nstream\n", width, height, buf.Len())
	p.write(buf.Bytes())
	p.print("\nendstream\nendobj\n")
	payload := fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im Do Q\n", width, height)
	p.object(n + 2)
	p.print("<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(payload), payload)
	return p.err
}

func newPDF(w *bounded, direction string) *pdfBook {
	p := &pdfBook{out: w, size: w.left, offsets: make([]int64, 3)}
	p.write([]byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"))
	p.object(1)
	dir := "L2R"
	if direction == "rtl" {
		dir = "R2L"
	}
	p.print("<< /Type /Catalog /Pages 2 0 R /PageLayout /SinglePage /ViewerPreferences << /Direction /%s >> >>\nendobj\n", dir)
	return p
}
func makePDF(pages []pageFile, w *bounded, mode string) error {
	l := scanLayout{"pdf", "whole", "ltr"}
	if mode == "comic" || mode == "manga" {
		l.spread = "split"
	}
	if mode == "manga" {
		l.direction = "rtl"
	}
	r := renderer{ctx: context.Background(), layout: l, sink: newPDF(w, l.direction)}
	if e := r.files(pages); e != nil {
		return e
	}
	return r.finish()
}
func (p *pdfBook) finish() error {
	p.object(2)
	p.print("<< /Type /Pages /Count %d /Kids [", (len(p.offsets)-3)/3)
	for i := 3; i < len(p.offsets); i += 3 {
		p.print("%d 0 R ", i)
	}
	p.print("] >>\nendobj\n")
	pos := p.size - p.out.left
	p.print("xref\n0 %d\n0000000000 65535 f \n", len(p.offsets))
	for _, off := range p.offsets[1:] {
		p.print("%010d 00000 n \n", off)
	}
	p.print("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(p.offsets), pos)
	return p.err
}
