package main

import (
	"errors"
	"strings"
)

// Persist the complete layout in jobs.mode, including on retry. Older jobs
// continue to use their original converter and existing mode identifiers.
type scanLayout struct{ format, spread, direction string }

var errLayout = errors.New("Проверьте параметры разворотов и формат книги")
var spreads = []Button{
	{"Половины + целиком ↻ 90°", "both"},
	{"Только половины", "split"},
	{"Только целиком ↻ 90°", "rotate"},
	{"Целиком без поворота", "whole"},
}
var directions = []Button{{"Справа налево", "rtl"}, {"Слева направо", "ltr"}}

func caption(list []Button, key string) string {
	for _, b := range list {
		if b.Data == key {
			return b.Label
		}
	}
	return ""
}
func parseLayout(mode string) (scanLayout, bool) {
	f, r, _ := strings.Cut(mode, "-")
	s, d, _ := strings.Cut(r, "-")
	return scanLayout{f, s, d}, (f == "pdf" || f == "epub") && caption(spreads, s) != "" && caption(directions, d) != ""
}
func layoutSummary(mode string) string {
	l, ok := parseLayout(mode)
	if !ok {
		return ""
	}
	return "\n" + caption(spreads, l.spread) + " · " + strings.ToLower(caption(directions, l.direction))
}

// Telegram and LuCI share the same decisions. Only terminal choices have an
// executable mode, so an incomplete form cannot submit a default conversion.
type question struct {
	Spreads, Directions, Formats []Button
	Hint                         string
}

func (c Config) question(name string, size int64, kind, spread, direction string) question {
	ext := extension(name)
	var q question
	if kinds[kind] == "" {
		return q
	}
	if (kind == "manga" || kind == "comic") && in(ext, comics+" mobi epub pdf") {
		q.Spreads = spreads
		if in(ext, "epub pdf") && size <= amazonLimit {
			q.Spreads = append([]Button{{"Оставить исходный " + strings.ToUpper(ext), "keep"}}, spreads...)
			if spread == "keep" {
				q.Formats = []Button{{strings.ToUpper(ext) + " · исходный файл", "keep"}}
				q.Hint = "Сохранятся исходные страницы и направление чтения."
				return q
			}
		}
		if caption(spreads, spread) == "" {
			q.Hint = "«Половины + целиком» даёт три листа на разворот. Сначала обе половины, затем вся картинка с поворотом на 90° по часовой стрелке. Вертикальные страницы останутся целыми."
			if kind == "comic" {
				q.Hint += " Сначала идёт левая половина."
			}
			return q
		}
		if kind == "manga" {
			q.Directions = directions
			if caption(directions, direction) == "" {
				q.Hint = "Это порядок половин разворота и направление чтения в EPUB. Порядок исходных картинок не меняется."
				return q
			}
		} else {
			direction = "ltr"
		}
		suffix := "-" + spread + "-" + direction
		if ext == "pdf" {
			q.Formats = []Button{{"PDF · обработать страницы", "pdf" + suffix}}
			q.Hint = "Текст и изображения сохраняются. Закладки, ссылки и заметки могут пропасть. Для отправки без изменений выберите исходный PDF."
			return q
		}
		q.Formats = []Button{{"PDF · для Paperwhite", "pdf" + suffix}, {"EPUB · фиксированные страницы", "epub" + suffix}}
		q.Hint = "Оба варианта сохраняют пропорции изображений. В PDF направление задаёт порядок половин, в EPUB также задаётся направление листания."
		if ext == "mobi" || ext == "epub" {
			q.Hint += " Для сканов без DRM. Отдельный текст будет свёрстан заново. Для обычной прозы выберите «Книга»."
		}
		return q
	}
	if in(ext, comics) {
		q.Formats = []Button{{"PDF · целые страницы", "auto"}}
		q.Hint = "Одно изображение на лист без разделения и поворота."
		return q
	}
	if in(ext, amazon) && size <= amazonLimit {
		q.Formats = append(q.Formats, Button{strings.ToUpper(ext) + " · исходный файл", "keep"})
	}
	if kind == "book" && in(ext, "epub pdf") && size <= amazonLimit {
		label := "EPUB · сменить обложку"
		if ext == "pdf" {
			label = "PDF · добавить обложку"
		}
		q.Formats = append(q.Formats, Button{label, "cover"})
	}
	if in(ext, "fb2 fbz fb2.zip mobi azw3 kfx txt") || c.Image != "" && ext != "epub" && ext != "pdf" {
		q.Formats = append(q.Formats, Button{"EPUB · преобразовать", "epub"})
	}
	q.Hint = "Amazon принимает этот формат. Можно отправить файл как есть."
	switch {
	case len(q.Formats) == 0:
		q.Hint = "Для этого формата нужен Calibre. Подключите его в LuCI или загрузите EPUB или PDF."
		if in(ext, amazon) && size > amazonLimit {
			q.Hint = errTooBig.Error()
		}
	case ext == "pdf" && kind == "book":
		q.Hint = "Можно сохранить PDF как есть или добавить обложку перед первой страницей. При пересборке закладки и заметки могут пропасть."
	case ext == "epub" && kind == "book":
		q.Hint = "Можно отправить оригинал или заменить обложку без повторной конвертации текста."
	case ext == "mobi":
		q.Formats = append(q.Formats, Button{"PDF · фиксированные страницы", "pdf-whole-ltr"})
		q.Hint = "Для MOBI без DRM. EPUB позволяет менять шрифт. В PDF текст и иллюстрации будут заново размещены на отдельных страницах."
	case in(ext, "azw3 kfx"):
		q.Hint = "Можно преобразовать файл без DRM в EPUB. Сложная вёрстка может измениться."
	case !in(ext, amazon):
		q.Hint = "Для Send to Kindle подготовлю EPUB. На ридере можно будет менять размер шрифта."
	case ext == "txt" && size <= amazonLimit:
		q.Hint = "Можно передать текст напрямую или собрать книгу в EPUB."
	case size > amazonLimit:
		q.Hint = "Исходник превышает 200 МБ. После преобразования бот проверит размер снова."
	}
	return q
}

func (c *chat) ask() (string, Rows, error) {
	name, size, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	if kinds[c.p.Kind] == "" {
		return "", nil, stale
	}
	c.p.Gallery = nil
	c.p.Nonce = nonce()
	c.p.Choice = Choice{}
	q := c.cfg.question(name, size, c.p.Kind, c.p.Spread, c.p.Direction)
	title, op, items := "Выберите формат", "format", q.Formats
	back, backOp := "← Тип издания", "again"
	if len(q.Spreads) > 0 {
		switch {
		case c.p.Spread == "":
			title, op, items = "Как показать горизонтальные страницы?", "spread", q.Spreads
		case len(q.Directions) > 0 && c.p.Direction == "":
			title, op, items = "В каком направлении читать мангу?", "direction", q.Directions
			back, backOp = "← Развороты", "layoutback"
		case c.p.Direction != "":
			back, backOp = "← Направление", "layoutback"
		default:
			back, backOp = "← Развороты", "layoutback"
		}
	}
	var rows Rows
	for _, item := range items {
		rows.add(item.Label, op+":"+c.p.Nonce+":"+item.Data)
	}
	rows = append(rows, []Button{{back, backOp + ":" + c.p.Nonce}, {"Отменить", "cancel:" + c.p.Nonce}})
	summary := ""
	if c.p.Spread != "" {
		summary = "\n" + caption(spreads, c.p.Spread)
	}
	if c.p.Direction != "" {
		summary += " · " + strings.ToLower(caption(directions, c.p.Direction))
	}
	return title + "\n\n" + name + " · " + kinds[c.p.Kind] + summary + "\n\n" + q.Hint, rows, nil
}
