package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Keep the original ZIP entries, including fonts, styles, chapter markup,
// identifiers and navigation. Only the small XML files are held in memory.
func coverEPUB(ctx context.Context, input, out string, cover []byte, limit int64) error {
	z, e := zip.OpenReader(input)
	if e != nil {
		return e
	}
	defer z.Close()
	if len(z.File) > 30000 || len(z.File) == 0 || z.File[0].Name != "mimetype" {
		return errCoverBook
	}
	p := publication{files: map[string]*zip.File{}, remaining: 12 * mib}
	for _, f := range z.File {
		if p.files[f.Name] != nil || !fs.ValidPath(strings.TrimSuffix(f.Name, "/")) {
			return errCoverBook
		}
		p.files[f.Name] = f
	}
	if p.files["META-INF/encryption.xml"] != nil || p.files["META-INF/signatures.xml"] != nil {
		return errCoverBook
	}
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if p.readXML("META-INF/container.xml", 64<<10, &container) != nil || len(container.Root) != 1 {
		return errCoverBook
	}
	root := container.Root[0].Path
	raw, e := p.coverBytes(root, 4*mib)
	if e != nil {
		return e
	}
	changes, e := p.coverChanges(root, raw, cover)
	if e != nil {
		return e
	}
	file, e := os.Create(out)
	if e != nil {
		return e
	}
	defer file.Close()
	writer := zip.NewWriter(&bounded{file, limit})
	write := func(name string) error {
		w, err := writer.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(changes[name])
		delete(changes, name)
		return err
	}
	for _, f := range z.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, ok := changes[f.Name]; ok {
			e = write(f.Name)
		} else {
			e = writer.Copy(f)
		}
		if e != nil {
			return e
		}
	}
	for name := range changes {
		if e = write(name); e != nil {
			return e
		}
	}
	if e = writer.Close(); e != nil {
		return e
	}
	return file.Sync()
}

func (p *publication) coverBytes(name string, limit int64) ([]byte, error) {
	f, e := p.open(name, limit)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

type coverItem struct {
	ID    string `xml:"id,attr"`
	Href  string `xml:"href,attr"`
	Type  string `xml:"media-type,attr"`
	Props string `xml:"properties,attr"`
}
type coverPackage struct {
	UID         string `xml:"unique-identifier,attr"`
	Identifiers []struct {
		ID   string `xml:"id,attr"`
		Text string `xml:",chardata"`
	} `xml:"metadata>identifier"`
	Title   string      `xml:"metadata>title"`
	Version string      `xml:"version,attr"`
	Items   []coverItem `xml:"manifest>item"`
	Spine   []struct {
		Ref string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
	Meta []struct {
		Name    string `xml:"name,attr"`
		Content string `xml:"content,attr"`
	} `xml:"metadata>meta"`
	Guide []struct {
		Type string `xml:"type,attr"`
		Href string `xml:"href,attr"`
	} `xml:"guide>reference"`
}

// Detect an existing frontispiece by its reference, never by assuming the
// first picture in the book is expendable. Also handles SVG wrappers.
func pageImages(doc string, data []byte) []string {
	var names []string
	dec := html.NewTokenizer(bytes.NewReader(data))
	for {
		token := dec.Next()
		if token == html.ErrorToken {
			return names
		}
		if token != html.StartTagToken && token != html.SelfClosingTagToken {
			continue
		}
		tag := dec.Token()
		if tag.Data != "img" && tag.Data != "image" {
			continue
		}
		for _, a := range tag.Attr {
			if a.Key == "src" || a.Key == "href" || a.Key == "xlink:href" {
				names = append(names, localResource(doc, a.Val))
				break
			}
		}
	}
}

func (p *publication) coverChanges(root string, raw, cover []byte) (map[string][]byte, error) {
	var pkg coverPackage
	if xml.Unmarshal(raw, &pkg) != nil || len(pkg.Spine) == 0 || !(strings.HasPrefix(pkg.Version, "2.") || strings.HasPrefix(pkg.Version, "3.")) {
		return nil, errCoverBook
	}
	v3 := strings.HasPrefix(pkg.Version, "3.")
	var id, first, guide string
	var hasMeta, hasProp bool
	items := map[string]coverItem{}
	images := map[string]string{}
	for _, meta := range pkg.Meta {
		if meta.Name == "cover" {
			if hasMeta || meta.Content == "" {
				return nil, errCoverBook
			}
			id, hasMeta = meta.Content, true
		}
	}
	for _, it := range pkg.Items {
		if _, ok := items[it.ID]; ok || it.ID == "" {
			return nil, errCoverBook
		}
		items[it.ID] = it
		name := localResource(root, it.Href)
		if pkg.Spine[0].Ref == it.ID {
			first = name
		}
		if strings.HasPrefix(it.Type, "image/") {
			images[name] = it.ID
		}
		if slices.Contains(strings.Fields(it.Props), "cover-image") {
			if id != "" && id != it.ID {
				return nil, errCoverBook
			}
			id, hasProp = it.ID, true
		}
	}
	if first == "" {
		return nil, errCoverBook
	}
	for _, ref := range pkg.Guide {
		if ref.Type == "cover" {
			guide = localResource(root, ref.Href)
		}
	}
	changes := map[string][]byte{}
	// Some Boko imports have a package identifier but an empty NCX UID.
	// Only repair the exact empty marker; never replace a non-empty UID.
	for _, it := range pkg.Items {
		if it.Type != "application/x-dtbncx+xml" || pkg.UID == "" {
			continue
		}
		name := localResource(root, it.Href)
		const empty = `<meta name="dtb:uid" content=""/>`
		if ncx, err := p.coverBytes(name, 2*mib); err == nil && bytes.Contains(ncx, []byte(empty)) {
			for _, v := range pkg.Identifiers {
				if v.ID == pkg.UID && v.Text != "" {
					fixed := `<meta name="dtb:uid" content="` + html.EscapeString(v.Text) + `"/>`
					changes[name] = bytes.Replace(ncx, []byte(empty), []byte(fixed), 1)
					break
				}
			}
		}
		break
	}
	var firstPage []byte
	var links []string
	if items[pkg.Spine[0].Ref].Type == "application/xhtml+xml" {
		var err error
		firstPage, err = p.coverBytes(first, 4*mib)
		if err != nil {
			return nil, err
		}
		if pkg.Title != "" && bytes.Contains(firstPage, []byte("<head>\n</head>")) {
			firstPage = bytes.Replace(firstPage, []byte("<head>\n</head>"), []byte("<head><title>"+html.EscapeString(pkg.Title)+"</title></head>"), 1)
			changes[first] = firstPage
		}
		links = pageImages(first, firstPage)
	}
	if id == "" && len(links) == 1 && (first == guide || strings.EqualFold(path.Base(first), "cover.xhtml")) {
		id = images[links[0]]
	}
	// New resources live beside the OPF. Use fresh IDs and names so an
	// unrelated file or XML identifier cannot be overwritten.
	key := "kdb" + nonce()
	imageHref, pageHref := key+".jpg", key+".xhtml"
	imageName, pageName := localResource(root, imageHref), localResource(root, pageHref)
	if p.files[imageName] != nil || p.files[pageName] != nil || bytes.Contains(raw, []byte(key)) {
		return nil, errCoverBook
	}
	var meta, manifest, spine string
	if id == "" {
		id = key
		prop := ""
		if v3 {
			prop = ` properties="cover-image"`
		}
		manifest = `<item id="` + id + `" href="` + imageHref + `" media-type="image/jpeg"` + prop + `/>`
	} else {
		item := items[id]
		imageName = localResource(root, item.Href)
		if imageName == "" || p.files[imageName] == nil {
			return nil, errCoverBook
		}
		switch item.Type {
		case "image/jpeg":
		case "image/png":
			img, err := jpeg.Decode(bytes.NewReader(cover))
			if err != nil {
				return nil, err
			}
			var b bytes.Buffer
			if err = png.Encode(&b, img); err != nil {
				return nil, err
			}
			cover = b.Bytes()
		default:
			return nil, errCoverBook
		}
		imageHref = item.Href
	}
	changes[imageName] = cover
	if !hasMeta {
		meta = `<meta name="cover" content="` + html.EscapeString(id) + `"/>`
	}
	if slices.Contains(links, imageName) {
		// FB2CNG uses an SVG with "slice" which crops non-square covers.
		if len(links) == 1 && bytes.Contains(firstPage, []byte("xMidYMid slice")) {
			changes[first] = bytes.ReplaceAll(firstPage, []byte("xMidYMid slice"), []byte("xMidYMid meet"))
		}
	} else if first != imageName && guide == "" {
		manifest += `<item id="` + key + `-page" href="` + pageHref + `" media-type="application/xhtml+xml"/>`
		spine = `<itemref idref="` + key + `-page"/>`
		changes[pageName] = []byte(`<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Обложка</title>
<style type="text/css">html,body,div{margin:0;padding:0;width:100%;height:100%;text-align:center}img{max-width:100%;max-height:100%}</style>
</head><body><div><img alt="Обложка" src="` + html.EscapeString(imageHref) + `"/></div></body></html>`)
	}
	mark := ""
	if v3 && !hasProp && id != key {
		mark = id
	}
	opf, err := patchPackage(raw, meta, manifest, spine, mark)
	if err != nil {
		return nil, err
	}
	changes[root] = opf
	return changes, nil
}

// Insert at XML token boundaries instead of round-tripping the entire OPF.
// This preserves namespace prefixes, DOCTYPE, unknown metadata and whitespace.
func patchPackage(raw []byte, meta, manifest, spine, mark string) ([]byte, error) {
	additions := map[string]string{"metadata": meta, "manifest": manifest, "spine": spine}
	var out bytes.Buffer
	last, depth := 0, 0
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		start := int(dec.InputOffset())
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && t.Name.Local == "spine" && spine != "" {
				out.Write(raw[last:end])
				out.WriteString(opfChildren(t.Name.Space, spine))
				last = end
				delete(additions, "spine")
			}
			if mark == "" || depth != 3 || t.Name.Local != "item" {
				continue
			}
			var found, props bool
			for _, a := range t.Attr {
				if a.Name.Local == "id" && a.Value == mark {
					found = true
				}
			}
			if !found {
				continue
			}
			out.Write(raw[last:start])
			out.WriteString("<" + qualified(t.Name))
			for _, a := range t.Attr {
				if a.Name.Local == "properties" {
					a.Value = strings.TrimSpace(a.Value + " cover-image")
					props = true
				}
				out.WriteString(" " + qualified(a.Name) + `="` + html.EscapeString(a.Value) + `"`)
			}
			if !props {
				out.WriteString(` properties="cover-image"`)
			}
			if raw[end-2] == '/' {
				out.WriteByte('/')
			}
			out.WriteByte('>')
			last = end
			mark = ""
		case xml.EndElement:
			if depth == 2 && t.Name.Local != "spine" {
				if add := additions[t.Name.Local]; add != "" {
					out.Write(raw[last:start])
					out.WriteString(opfChildren(t.Name.Space, add))
					last = start
					delete(additions, t.Name.Local)
				}
			}
			depth--
		}
	}
	if mark != "" {
		return nil, errCoverBook
	}
	for _, v := range additions {
		if v != "" {
			return nil, errCoverBook
		}
	}
	out.Write(raw[last:])
	return out.Bytes(), nil
}
func qualified(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}
func opfChildren(prefix, markup string) string {
	if prefix == "" {
		return markup
	}
	return strings.ReplaceAll(markup, "<", "<"+prefix+":")
}
