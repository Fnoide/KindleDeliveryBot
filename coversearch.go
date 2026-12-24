package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A gallery belongs to the active draft. Callbacks carry a nonce and an
// index, never a URL, a filename or a Telegram user's search string.
type gallery struct {
	Query coverQuery `json:"query"`
	Hits  []coverHit `json:"hits,omitempty"`
	Index int        `json:"index,omitempty"`
}

func (c *chat) coverAction(op, arg string) (string, Rows, error) {
	name, _, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	if _, e = c.selection(c.p.Choice.Mode); e != nil || !coverAllowed(name, c.p.Choice.Mode) {
		return "", nil, stale
	}
	g := c.p.Gallery
	if op == "lookup" {
		q := suggestQuery(filepath.Join(c.folder(c.p.Draft), "source"), name)
		return c.findCovers(q)
	}
	if g == nil {
		return "", nil, stale
	}
	switch op {
	case "requery":
		return c.findCovers(parseQuery(arg))
	case "bytitle":
		return c.findCovers(coverQuery{Title: g.Query.Title})
	case "byisbn":
		return c.findCovers(coverQuery{ISBN: g.Query.ISBN})
	case "browse":
		i, e := strconv.Atoi(arg)
		if e != nil || i < 0 || i >= len(g.Hits) {
			return "", nil, stale
		}
		g.Index = i
		return c.galleryPage("")
	case "pickcover":
		if g.Index < 0 || g.Index >= len(g.Hits) {
			return "", nil, stale
		}
		data, e := catalog.download(c.ctx, g.Hits[g.Index].ID)
		if e != nil {
			return c.galleryPage(e.Error())
		}
		if err := c.setCover(c.uid, c.p.Draft, data); err != nil {
			return c.galleryPage(err.Error())
		}
		return c.devices(c.p.Choice.Mode)
	}
	return "", nil, stale
}
func (c *chat) findCovers(q coverQuery) (string, Rows, error) {
	c.p.WaitCover = false
	g := &gallery{Query: q}
	c.p.Gallery = g
	if q.label() == "" {
		return c.galleryPage("Не удалось определить книгу.")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 11*time.Second)
	defer cancel()
	res, err := catalog.search(ctx, q)
	if err != nil {
		return c.galleryPage(err.Error())
	}
	if res.Work != "" && len(res.Hits) < searchLimit {
		if err = catalog.editions(ctx, &res); err != nil && len(res.Hits) == 0 {
			return c.galleryPage(err.Error())
		}
	}
	g.Hits = res.Hits
	if len(g.Hits) == 0 {
		return c.galleryPage("Обложек не нашлось. Попробуйте оригинальное название или уточните автора.")
	}
	return c.galleryPage("")
}

func (c *chat) galleryPage(warning string) (string, Rows, error) {
	g := c.p.Gallery
	c.p.Nonce = nonce()
	key := ":" + c.p.Nonce
	text := "Обложки · Open Library"
	var rows Rows
	if warning != "" {
		text += "\n\n" + warning
	}
	if g.Index >= 0 && g.Index < len(g.Hits) {
		h := g.Hits[g.Index]
		text += fmt.Sprintf("\n\n%d из %d · %s", g.Index+1, len(g.Hits), h.Title)
		if h.Author != "" {
			text += "\n" + h.Author
		}
		n := len(g.Hits)
		if n > 1 {
			rows = append(rows, []Button{{"← Предыдущая", "browse" + key + ":" + strconv.Itoa((g.Index+n-1)%n)}, {"Следующая →", "browse" + key + ":" + strconv.Itoa((g.Index+1)%n)}})
		}
		rows = append(rows, []Button{{"✓ Выбрать", "pickcover" + key}, {"Увеличить ↗", "preview:" + strconv.FormatInt(h.ID, 10)}})
	} else if g.Query.label() != "" {
		text += "\n\nЗапрос · " + g.Query.label()
	}
	if g.Query.Author != "" {
		rows.add("Искать только по названию", "bytitle"+key)
	}
	if g.Query.ISBN != "" && g.Query.Title != "" {
		rows.add("По ISBN "+g.Query.ISBN, "byisbn"+key)
	}
	text += "\n\nДля другого поиска пришлите название, ISBN или текст вида «Дюна | Герберт»."
	rows = append(rows, []Button{{"← Назад", "coverback" + key}, {"Загрузить свою", "cover" + key}})
	return text, rows, nil
}

func (r Rows) keyboard() ([][]Params, int64) {
	var preview int64
	keyboard := make([][]Params, 0, len(r))
	for _, row := range r {
		buttons := make([]Params, 0, len(row))
		for _, button := range row {
			p := Params{"text": button.Label}
			kind, value, _ := strings.Cut(button.Data, ":")
			switch kind {
			case "preview":
				preview, _ = strconv.ParseInt(value, 10, 64)
				p["url"] = coverURL(preview, "L")
			case "link":
				p["url"] = value
			case "copy":
				p["copy_text"] = Params{"text": value}
			default:
				p["callback_data"] = button.Data
			}
			buttons = append(buttons, p)
		}
		keyboard = append(keyboard, buttons)
	}
	return keyboard, preview
}
