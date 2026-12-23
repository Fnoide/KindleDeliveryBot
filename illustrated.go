package main

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"encoding/xml"
	"image"
	"image/color"
	"image/draw"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/net/html"
)

// A KF8-only file can be distributed with the .mobi suffix. Feeding it to
// Boko's MOBI6 importer leaves unresolved kindle:embed references.
func (c Config) importMOBI(ctx context.Context, input, out, dir string) error {
	f, e := os.Open(input)
	if e != nil {
		return e
	}
	var pdb [86]byte
	_, e = io.ReadFull(f, pdb[:])
	if e != nil || string(pdb[60:68]) != "BOOKMOBI" {
		f.Close()
		return errPages
	}
	offset := int64(binary.BigEndian.Uint32(pdb[78:82]))
	var record [112]byte
	_, e = f.ReadAt(record[:], offset)
	f.Close()
	if e != nil || offset < 86 || string(record[16:20]) != "MOBI" || binary.BigEndian.Uint16(record[12:14]) != 0 {
		return errPages
	}
	source := "mobi"
	if binary.BigEndian.Uint32(record[36:40]) == 8 {
		source = "azw3"
	}
	if e = c.command(ctx, dir, "boko", "convert", "--from", source, input, out); e != nil {
		return errPages
	}
	return validOutput(out, "epub", c.Max*mib)
}

type publication struct {
	files     map[string]*zip.File
	remaining int64
}

func (p *publication) open(name string, limit int64) (io.ReadCloser, error) {
	f := p.files[name]
	if f == nil || p.remaining <= 0 || f.UncompressedSize64 > uint64(min(p.remaining, limit)) {
		return nil, errPages
	}
	p.remaining -= int64(f.UncompressedSize64)
	return f.Open()
}
func (p *publication) readXML(name string, maxBytes int64, dst any) error {
	f, err := p.open(name, maxBytes)
	if err != nil {
		return err
	}
	defer f.Close()
	if xml.NewDecoder(f).Decode(dst) != nil {
		return errPages
	}
	return nil
}
func localResource(doc, ref string) string {
	u, e := url.Parse(ref)
	if e != nil || u.IsAbs() || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") || strings.Contains(u.Path, "\\") {
		return ""
	}
	name := path.Join(path.Dir(doc), u.Path)
	if !fs.ValidPath(name) {
		return ""
	}
	return name
}

// Follow the spine and then the image references within each document.
// Archive order and filenames may differ from page order; repeated pages
// must stay in the book. Never open external URLs or extract archive paths.
func (r *renderer) ebook(file string, limit int64) error {
	z, e := zip.OpenReader(file)
	if e != nil {
		return errPages
	}
	defer z.Close()
	if len(z.File) > 30000 {
		return errPages
	}
	p := publication{files: map[string]*zip.File{}, remaining: 2*limit + 16*mib}
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if p.files[f.Name] != nil {
			return errPages
		}
		p.files[f.Name] = f
	}
	if p.files["META-INF/encryption.xml"] != nil {
		return errPages
	}
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if p.readXML("META-INF/container.xml", 64<<10, &container) != nil || len(container.Root) == 0 {
		return errPages
	}
	var pkg struct {
		Items []struct {
			ID    string `xml:"id,attr"`
			Href  string `xml:"href,attr"`
			Type  string `xml:"media-type,attr"`
			Props string `xml:"properties,attr"`
		} `xml:"manifest>item"`
		Spine []struct {
			Ref    string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"spine>itemref"`
	}
	root := container.Root[0].Path
	if p.readXML(root, 4*mib, &pkg) != nil || len(pkg.Spine) > 6000 {
		return errPages
	}
	ids := map[string]int{}
	for i, it := range pkg.Items {
		if _, ok := ids[it.ID]; ok {
			return errPages
		}
		ids[it.ID] = i
	}
	t := textPages{r: r}
	defer t.close()
	for _, s := range pkg.Spine {
		if e = r.ctx.Err(); e != nil {
			return e
		}
		idx, ok := ids[s.Ref]
		if !ok {
			return errPages
		}
		item := pkg.Items[idx]
		if s.Linear == "no" && strings.Contains(" "+item.Props+" ", " nav ") {
			continue
		}
		doc := localResource(root, item.Href)
		if strings.HasPrefix(item.Type, "image/") && item.Type != "image/svg+xml" {
			if e = p.picture(r, doc); e != nil {
				return e
			}
			continue
		}
		f, err := p.open(doc, 8*mib)
		if err != nil {
			return err
		}
		err = p.chapter(&t, doc, f, item.Type == "image/svg+xml")
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
func (p *publication) picture(r *renderer, name string) error {
	first := true
	return r.image(func() (io.ReadCloser, error) {
		if first {
			first = false
			return p.open(name, 64*mib)
		}
		return p.files[name].Open()
	})
}

func (p *publication) chapter(t *textPages, doc string, source io.Reader, svg bool) error {
	dec := html.NewTokenizer(source)
	dec.SetMaxBuf(2 * mib)
	var skip string
	body, sawBody := svg, svg
	start := t.r.count
	var line strings.Builder
	flush := func() error {
		text := strings.Join(strings.Fields(line.String()), " ")
		line.Reset()
		if text == "" {
			return nil
		}
		return t.paragraph(text)
	}
	for {
		k := dec.Next()
		if k == html.ErrorToken {
			if dec.Err() == io.EOF {
				break
			}
			return errPages
		}
		if k == html.TextToken {
			if body && skip == "" {
				part := dec.Text()
				if line.Len()+len(part) > mib {
					return errPages
				}
				line.Write(part)
			}
			continue
		}
		if k != html.StartTagToken && k != html.SelfClosingTagToken && k != html.EndTagToken {
			continue
		}
		tag := dec.Token()
		if skip != "" {
			if k == html.EndTagToken && tag.Data == skip {
				skip = ""
			}
			continue
		}
		switch k {
		case html.StartTagToken, html.SelfClosingTagToken:
			switch tag.Data {
			case "body":
				body, sawBody = true, true
			case "script", "style", "desc", "title":
				if k == html.StartTagToken {
					skip = tag.Data
				}
			case "img", "image":
				if !body {
					continue
				}
				if e := flush(); e != nil {
					return e
				}
				if e := t.flush(); e != nil {
					return e
				}
				ref := ""
				for _, a := range tag.Attr {
					if a.Key == "src" || a.Key == "href" || a.Key == "xlink:href" {
						ref = a.Val
						break
					}
				}
				if e := p.picture(t.r, localResource(doc, ref)); e != nil {
					return e
				}
			case "br", "hr", "p", "div":
				if e := flush(); e != nil {
					return e
				}
			case "path", "canvas", "object", "iframe", "video":
				if body {
					return errPages
				}
			}
		case html.EndTagToken:
			switch tag.Data {
			case "p", "div", "section", "li", "h1", "h2", "h3", "h4", "h5", "h6", "body", "tr":
				if e := flush(); e != nil {
					return e
				}
			}
			if tag.Data == "body" {
				body = false
			}
		}
	}
	if !sawBody || skip != "" {
		return errPages
	}
	if e := flush(); e != nil {
		return e
	}
	if e := t.flush(); e != nil {
		return e
	}
	// A truly empty document is a blank page. Unsupported/missing image
	// references fail earlier and must never silently become blank sheets.
	if t.r.count == start {
		if svg {
			return errPages
		}
		return t.r.emit(whiteSheet())
	}
	return nil
}

// Basic repagination for mixed MOBI chapters. Retain the text in reading
// order instead of silently turning an illustrated book into a cover only.
type textPages struct {
	r     *renderer
	face  font.Face
	sheet *image.Gray
	y     int
}

func whiteSheet() *image.Gray {
	g := image.NewGray(image.Rect(0, 0, 1264, 1680))
	draw.Draw(g, g.Bounds(), image.White, image.Point{}, draw.Src)
	return g
}
func (t *textPages) close() {
	if t.face != nil {
		t.face.Close()
	}
}
func (t *textPages) flush() error {
	if t.sheet == nil {
		return nil
	}
	e := t.r.emit(t.sheet)
	t.sheet = nil
	return e
}
func (t *textPages) paragraph(text string) error {
	if t.face == nil {
		f, e := opentype.Parse(goregular.TTF)
		if e != nil {
			return e
		}
		t.face, e = opentype.NewFace(f, &opentype.FaceOptions{Size: 42, DPI: 72})
		if e != nil {
			return e
		}
	}
	d := font.Drawer{Face: t.face, Src: image.NewUniform(color.Black)}
	var line strings.Builder
	width := fixed.Int26_6(0)
	const maxWidth = fixed.Int26_6(1136 << 6)
	next := func() error {
		if line.Len() == 0 {
			return nil
		}
		if t.y > 1600 {
			if e := t.flush(); e != nil {
				return e
			}
		}
		if t.sheet == nil {
			t.sheet = whiteSheet()
			t.y = 100
		}
		d.Dst = t.sheet
		d.Dot = fixed.P(64, t.y)
		d.DrawString(line.String())
		t.y += 58
		line.Reset()
		width = 0
		return nil
	}
	space, _ := t.face.GlyphAdvance(' ')
	for _, word := range strings.Fields(text) {
		if len(word) > 32768 {
			return errPages
		}
		if width != 0 && width+space+d.MeasureString(word) > maxWidth {
			if e := next(); e != nil {
				return e
			}
		}
		if width != 0 {
			line.WriteByte(' ')
			width += space
		}
		for _, c := range word {
			if c == '\u00ad' || c == '\u200b' || c == '\ufeff' {
				continue
			}
			v, ok := t.face.GlyphAdvance(c)
			if !ok {
				return errSymbols
			}
			if width+v > maxWidth {
				if e := next(); e != nil {
					return e
				}
			}
			line.WriteRune(c)
			width += v
		}
	}
	if e := next(); e != nil {
		return e
	}
	t.y += 18
	return nil
}
