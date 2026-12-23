package main

import (
	"context"
	"errors"
	"image"
	_ "image/gif"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	errPages      = errors.New("Не удалось прочитать все страницы. Проверьте исходник и отсутствие DRM. Для текстового MOBI выберите «Книга → EPUB».")
	errSymbols    = errors.New("Для части символов нет шрифта. Чтобы сохранить текст, выберите «Книга → EPUB».")
	errResolution = errors.New("Слишком большая страница для NanoPi. Уменьшите разрешение сканов и повторите.")
)

type pageSink interface {
	add(*image.Gray) error
	finish() error
}
type renderer struct {
	ctx    context.Context
	layout scanLayout
	sink   pageSink
	count  int
}

func (r *renderer) emit(gray *image.Gray) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.count >= 18000 {
		return errPages
	}
	r.count++
	return r.sink.add(gray)
}
func (r *renderer) finish() error {
	if r.count == 0 {
		return errPages
	}
	return r.sink.finish()
}
func (r *renderer) page(src image.Image) error {
	rect := src.Bounds()
	if rect.Dx() <= rect.Dy() || r.layout.spread == "whole" {
		return r.emit(fitPage(src, rect, false))
	}
	if r.layout.spread != "rotate" {
		a, b := rect, rect
		a.Max.X = rect.Min.X + rect.Dx()/2
		b.Min.X = a.Max.X
		if r.layout.direction == "rtl" {
			a, b = b, a
		}
		for _, part := range []image.Rectangle{a, b} {
			if err := r.emit(fitPage(src, part, false)); err != nil {
				return err
			}
		}
	}
	if r.layout.spread == "both" || r.layout.spread == "rotate" {
		return r.emit(fitPage(src, rect, true))
	}
	return nil
}
func (r *renderer) image(open func() (io.ReadCloser, error)) error {
	if e := r.ctx.Err(); e != nil {
		return e
	}
	f, e := open()
	if e != nil {
		return errPages
	}
	cfg, _, e := image.DecodeConfig(io.LimitReader(f, 64*mib))
	f.Close()
	if e != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return errPages
	}
	if cfg.Width > 32000 || cfg.Height > 32000 || int64(cfg.Width)*int64(cfg.Height) > 24000000 {
		return errResolution
	}
	f, e = open()
	if e != nil {
		return errPages
	}
	im, _, e := image.Decode(io.LimitReader(f, 64*mib))
	f.Close()
	if e != nil || im.Bounds().Dx() != cfg.Width || im.Bounds().Dy() != cfg.Height {
		return errPages
	}
	return r.page(im)
}
func (r *renderer) files(pages []pageFile) error {
	for _, p := range pages {
		if err := r.image(func() (io.ReadCloser, error) { return os.Open(p.file) }); err != nil {
			return err
		}
	}
	return nil
}
func (c Config) renderVolume(ctx context.Context, j Job, input, out, dir string, l scanLayout) error {
	ext := extension(j.Source)
	var pages []pageFile
	var err error
	switch {
	case in(ext, comics):
		limit := min(2*c.Max*mib, freeSpace(dir)-64*mib)
		if limit <= 0 {
			return errors.New("мало места на диске")
		}
		pages, err = unpackPages(input, dir, ext, limit)
		if err != nil {
			return err
		}
	case ext == "mobi":
		st, e := os.Stat(input)
		if e != nil {
			return e
		}
		if freeSpace(dir) < st.Size()+64*mib {
			return errors.New("мало места на диске")
		}
		source := filepath.Join(dir, "source.epub")
		if err = c.importMOBI(ctx, input, source, dir); err != nil {
			return err
		}
		input = source
	case ext == "pdf":
		return arrangePDF(ctx, input, out, l, c.Max*mib, j.Cover)
	case ext != "epub":
		return errLayout
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	w := &bounded{f, min(c.Max*mib, freeSpace(dir)-32*mib)}
	r := renderer{ctx: ctx, layout: l}
	if l.format == "pdf" {
		r.sink = newPDF(w, l.direction)
	} else {
		r.sink, err = newFixedEPUB(w, strings.TrimSuffix(j.Source, filepath.Ext(j.Source)), l.direction)
		if err != nil {
			return err
		}
	}
	if len(j.Cover) > 0 {
		cover, err := grayCover(j.Cover)
		if err != nil {
			return err
		}
		// The cover is a single leaf, never split it as a spread.
		if err = r.sink.add(cover); err != nil {
			return err
		}
	}
	if pages != nil {
		err = r.files(pages)
	} else {
		err = r.ebook(input, c.Max*mib)
	}
	if err != nil {
		return err
	}
	if err = r.finish(); err != nil {
		return err
	}
	return f.Sync()
}
