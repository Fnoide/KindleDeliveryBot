package main

import (
	"bytes"
	"database/sql"
	"errors"
	"image"
	"image/jpeg"

	"golang.org/x/image/draw"
)

const maxCover = 8 * mib
const coverHint = "Прикрепите одно фото или файл JPEG, PNG или WebP до 8 МиБ и 12 мегапикселей."

var (
	errCoverRequired = errors.New("Сначала выберите обложку.")
	errCoverFile     = errors.New("Не удалось прочитать обложку. " + coverHint)
	errCoverBook     = errors.New("Не удалось встроить обложку. Проверьте EPUB или отправьте книгу без замены обложки.")
)

// Keep the original file and metadata out of the queue. Decode only after
// validating the image header and cap the working set on 1 GiB routers.
func normalizeCover(src []byte) ([]byte, error) {
	if len(src) == 0 || len(src) > maxCover {
		return nil, errCoverFile
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(src))
	if e != nil || !in(format, "jpeg png webp") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12000 || cfg.Height > 12000 || cfg.Width*cfg.Height > 12000000 {
		return nil, errCoverFile
	}
	im, _, e := image.Decode(bytes.NewReader(src))
	if e != nil || im.Bounds().Dx() != cfg.Width || im.Bounds().Dy() != cfg.Height {
		return nil, errCoverFile
	}
	scale := min(1.0, 1264.0/float64(cfg.Width), 1680.0/float64(cfg.Height))
	bounds := image.Rect(0, 0, max(1, int(float64(cfg.Width)*scale+.5)), max(1, int(float64(cfg.Height)*scale+.5)))
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, bounds, im, im.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}) != nil {
		return nil, errCoverFile
	}
	return buf.Bytes(), nil
}

func (c *chat) coverPrompt(warning string) (string, Rows, error) {
	name, _, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	mode := c.p.Choice.Mode
	if !coverAllowed(name, mode) {
		return "", nil, stale
	}
	c.p.Gallery = nil
	c.p.WaitCover = true
	c.p.Nonce = nonce()
	hint := "Бот заменит обложку в EPUB или добавит её, если обложки нет."
	if isVolume(mode) || mode == "auto" || extension(name) == "pdf" {
		hint = "Обложка станет отдельной первой страницей. Все исходные страницы сохранятся."
	}
	if warning == "" {
		warning = coverHint
	}
	return "Своя обложка\n\n" + name + "\n" + hint + "\n\n" + warning, Rows{{{"🔎 Найти обложку · все каталоги", "lookup:" + c.p.Nonce}}, {{"← Назад", "coverback:" + c.p.Nonce}, {"Отменить книгу", "cancel:" + c.p.Nonce}}}, nil
}

func (c *chat) receiveCover(m Message) (string, Rows, error) {
	if _, err := c.selection(c.p.Choice.Mode); err != nil {
		return "", nil, err
	}
	var d Doc
	if m.Document != nil {
		d = *m.Document
	} else {
		var largest int64
		for _, p := range m.Photo {
			if p.Width*p.Height >= largest {
				largest = p.Width * p.Height
				d = p.Doc
			}
		}
	}
	if d.ID == "" {
		return c.coverPrompt(coverHint)
	}
	if d.Size == 0 {
		var info Doc
		if e := c.api.call(c.ctx, "getFile", Params{"file_id": d.ID}, &info); e != nil {
			return c.coverPrompt("Не удалось получить фото. " + coverHint)
		}
		d.Size = info.Size
	}
	if d.Size <= 0 || d.Size > maxCover {
		return c.coverPrompt(errCoverFile.Error())
	}
	var buf bytes.Buffer
	w := &bounded{&buf, d.Size}
	if err := c.api.download(c.ctx, d, w); err != nil || w.left != 0 {
		return c.coverPrompt("Не удалось загрузить фото. " + coverHint)
	}
	img, e := normalizeCover(buf.Bytes())
	if e != nil {
		return c.coverPrompt(e.Error())
	}
	if e = c.setCover(c.uid, c.p.Draft, img); e != nil {
		return c.coverPrompt(e.Error())
	}
	return c.devices(c.p.Choice.Mode)
}

func coverAllowed(name, mode string) bool {
	if _, err := plan(name, mode); err != nil {
		return false
	}
	switch mode {
	case "cover", "epub":
		return true
	case "auto":
		return in(extension(name), comics)
	default:
		return isVolume(mode)
	}
}
func isVolume(mode string) bool { _, ok := parseLayout(mode); return ok }

func (s *Store) checkQueue(tx *sql.Tx) error {
	var total int64
	if err := tx.QueryRow(queueUsage).Scan(&total); err != nil {
		return err
	}
	if total > s.cfg.Queue*mib {
		return errors.New("Очередь заполнена, проверьте /queue")
	}
	return nil
}
func (s *Store) hasCover(uid, id int64) (bool, error) {
	var ok bool
	err := s.QueryRow("SELECT EXISTS(SELECT 1 FROM jobs JOIN job_covers ON job_id=id WHERE uid=? AND id=? AND state='draft')", uid, id).Scan(&ok)
	return ok, err
}

// Only the owner of an unsubmitted draft can replace its cover. An invalid
// replacement or quota failure leaves the previous image intact.
func (s *Store) setCover(uid, id int64, jpeg []byte) error {
	tx, e := s.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var result sql.Result
	if len(jpeg) == 0 {
		result, e = tx.Exec("DELETE FROM job_covers WHERE job_id IN (SELECT id FROM jobs WHERE id=? AND uid=? AND state='draft')", id, uid)
	} else {
		result, e = tx.Exec("INSERT OR REPLACE INTO job_covers SELECT id,? FROM jobs WHERE id=? AND uid=? AND state='draft'", jpeg, id, uid)
	}
	if e != nil {
		return e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return stale
	}
	if e = s.checkQueue(tx); e != nil {
		return e
	}
	return tx.Commit()
}

func grayCover(data []byte) (*image.Gray, error) {
	im, e := jpeg.Decode(bytes.NewReader(data))
	if e != nil {
		return nil, errCoverFile
	}
	return fitPage(im, im.Bounds(), false), nil
}
