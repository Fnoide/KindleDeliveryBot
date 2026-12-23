package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/benoitkugler/pdf/model"
	"github.com/benoitkugler/pdf/reader"
)

var (
	errPDF       = errors.New("Не удалось обработать этот PDF. Выберите «Оставить исходный PDF» или загрузите архив со сканами.")
	errPDFMemory = errors.New("Недостаточно свободной памяти для переразметки PDF. Отправьте исходный PDF или разделите его на тома.")
)

// A PDF already has a coordinate system and compressed image streams.
// Reuse those streams and change only the visible page rectangles/rotation.
// Do not carry link targets or actions over to a different page tree.
func pdfViews(page model.PageObject, l scanLayout) ([]model.PageNode, error) {
	if page.MediaBox == nil {
		return nil, errPDF
	}
	box := *page.MediaBox
	if c := page.CropBox; c != nil {
		box.Llx = max(box.Llx, c.Llx)
		box.Lly = max(box.Lly, c.Lly)
		box.Urx = min(box.Urx, c.Urx)
		box.Ury = min(box.Ury, c.Ury)
	}
	if box.Urx <= box.Llx || box.Ury <= box.Lly {
		return nil, errPDF
	}
	angle := page.Rotate.Degrees()
	view := func(b model.Rectangle, rot int) *model.PageObject {
		return &model.PageObject{MediaBox: &b, CropBox: &b, Resources: page.Resources, Contents: page.Contents, Group: page.Group, Rotate: model.NewRotation(rot)}
	}
	w, h := box.Width(), box.Height()
	sideways := angle == 90 || angle == 270
	if sideways {
		w, h = h, w
	}
	if w <= h || l.spread == "whole" {
		return []model.PageNode{view(box, angle)}, nil
	}
	var result []model.PageNode
	if l.spread != "rotate" {
		a, b := box, box
		if sideways {
			mid := (box.Lly + box.Ury) / 2
			a.Ury, b.Lly = mid, mid
		} else {
			mid := (box.Llx + box.Urx) / 2
			a.Urx, b.Llx = mid, mid
		}
		if (angle == 180 || angle == 270) != (l.direction == "rtl") {
			a, b = b, a
		}
		result = append(result, view(a, angle), view(b, angle))
	}
	if l.spread == "both" || l.spread == "rotate" {
		result = append(result, view(box, (angle+90)%360))
	}
	return result, nil
}
func arrangePDF(ctx context.Context, input, out string, l scanLayout, limit int64, cover []byte) (err error) {
	// Keep malformed documents from crashing the polling service.
	defer func() {
		if recover() != nil {
			err = errPDF
		}
	}()
	st, e := os.Stat(input)
	if e != nil {
		return e
	}
	// The PDF reader retains its input streams. Keep headroom for OpenWrt
	// and the local Telegram service; sending an unmodified file skips this.
	if m := availableMemory(); m > 0 && m < st.Size()*2+128*mib {
		return errPDFMemory
	}
	doc, protected, e := reader.ParsePDFFile(input, reader.Options{})
	if e != nil || protected != nil {
		return errPDF
	}
	var result model.Document
	dst := &result.Catalog
	dst.ViewerPreferences = &model.ViewerPreferences{DirectionRTL: l.direction == "rtl"}
	dst.PageLayout = "SinglePage"
	var visit func(*model.PageTree, *model.Rectangle, *model.ResourcesDict, int) error
	visit = func(tree *model.PageTree, box *model.Rectangle, resources *model.ResourcesDict, depth int) error {
		if depth > 64 {
			return errPDF
		}
		if tree.MediaBox != nil {
			box = tree.MediaBox
		}
		if tree.Resources != nil {
			resources = tree.Resources
		}
		for _, node := range tree.Kids {
			if e := ctx.Err(); e != nil {
				return e
			}
			switch n := node.(type) {
			case *model.PageTree:
				if e := visit(n, box, resources, depth+1); e != nil {
					return e
				}
			case *model.PageObject:
				page := *n
				if page.Resources == nil {
					page.Resources = resources
				}
				if page.MediaBox == nil {
					page.MediaBox = box
				}
				views, e := pdfViews(page, l)
				if e != nil {
					return e
				}
				dst.Pages.Kids = append(dst.Pages.Kids, views...)
				if len(dst.Pages.Kids) > 18000 {
					return errPDF
				}
			default:
				return errPDF
			}
		}
		return nil
	}
	if e = visit(&doc.Catalog.Pages, nil, nil, 0); e != nil {
		return e
	}
	if len(dst.Pages.Kids) == 0 {
		return errPDF
	}
	if len(cover) > 0 {
		gray, e := grayCover(cover)
		if e != nil {
			return e
		}
		var buf bytes.Buffer
		page := newPDF(&bounded{&buf, maxCover}, l.direction)
		if page.add(gray) != nil || page.finish() != nil {
			return errPDF
		}
		front, _, e := reader.ParsePDFReader(bytes.NewReader(buf.Bytes()), reader.Options{})
		if e != nil || len(front.Catalog.Pages.Kids) != 1 {
			return errPDF
		}
		dst.Pages.Kids = append(front.Catalog.Pages.Kids, dst.Pages.Kids...)
	}
	f, e := os.Create(out)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = result.Write(&bounded{f, min(limit, freeSpace(filepath.Dir(out))-32*mib)}, nil); e != nil {
		return errPDF
	}
	return f.Sync()
}
