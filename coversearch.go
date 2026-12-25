package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// A gallery belongs to the active draft. Callbacks carry a nonce and an
// index, never a URL, a filename or a Telegram user's search string.
type gallery struct {
	Query       coverQuery `json:"query"`
	Source      string     `json:"source,omitempty"`
	Unavailable []string   `json:"unavailable,omitempty"`
	Hits        []coverHit `json:"hits,omitempty"`
	Index       int        `json:"index,omitempty"`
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
		return c.findCovers(q, "all")
	}
	if g == nil {
		return "", nil, stale
	}
	switch op {
	case "catalog":
		return c.findCovers(g.Query, arg)
	case "requery":
		return c.findCovers(parseQuery(arg), g.Source)
	case "bytitle":
		return c.findCovers(coverQuery{Title: g.Query.Title}, g.Source)
	case "byisbn":
		return c.findCovers(coverQuery{ISBN: g.Query.ISBN}, g.Source)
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
		data, e := catalog.download(c.ctx, g.Hits[g.Index].key())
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
func (c *chat) findCovers(q coverQuery, source string) (string, Rows, error) {
	c.p.WaitCover = false
	if source == "" {
		source = "ol"
	}
	g := &gallery{Query: q, Source: source}
	c.p.Gallery = g
	if q.label() == "" {
		return c.galleryPage("Не удалось определить книгу.")
	}
	res, err := catalog.find(c.ctx, q, source, c.cfg.CoverKeys)
	if err != nil {
		return c.galleryPage(err.Error())
	}
	g.Unavailable = res.Unavailable
	g.Hits = res.Hits
	if len(g.Hits) == 0 {
		if len(g.Unavailable) > 0 {
			return c.galleryPage("Не удалось найти обложку. Повторите поиск позже или загрузите свою.")
		}
		return c.galleryPage("Обложек не нашлось. Попробуйте оригинальное название или уточните автора.")
	}
	return c.galleryPage("")
}

func (c *chat) galleryPage(warning string) (string, Rows, error) {
	g := c.p.Gallery
	c.p.Nonce = nonce()
	key := ":" + c.p.Nonce
	source := g.Source
	if source == "" {
		source = "ol"
	}
	text := "Обложки · " + sourceNames[source]
	var rows Rows
	if warning != "" {
		text += "\n\n" + warning
	}
	if g.Index >= 0 && g.Index < len(g.Hits) {
		h := g.Hits[g.Index]
		text += fmt.Sprintf("\n\n%d из %d", g.Index+1, len(g.Hits))
		if source == "all" {
			text += " · " + sourceNames[h.source()]
		}
		text += "\n" + h.Title
		if h.Author != "" {
			text += "\n" + h.Author
		}
		n := len(g.Hits)
		if n > 1 {
			rows = append(rows, []Button{{"← Предыдущая", "browse" + key + ":" + strconv.Itoa((g.Index+n-1)%n)}, {"Следующая →", "browse" + key + ":" + strconv.Itoa((g.Index+1)%n)}})
		}
		rows = append(rows, []Button{{"✓ Выбрать", "pickcover" + key}, {"Увеличить ↗", "preview:" + h.key()}})
	} else if g.Query.label() != "" {
		text += "\n\nЗапрос · " + g.Query.label()
	}
	if len(g.Unavailable) > 0 {
		text += "\n\nНедоступны · " + strings.Join(g.Unavailable, ", ")
	}
	if g.Query.label() != "" {
		buttons := []Button{}
		for _, src := range append([]string{"all"}, c.cfg.CoverKeys.sources()...) {
			if src == source || src == "wiki" && g.Query.Title == "" {
				continue
			}
			buttons = append(buttons, Button{sourceNames[src], "catalog" + key + ":" + src})
			if len(buttons) == 2 {
				rows = append(rows, buttons)
				buttons = nil
			}
		}
		if len(buttons) > 0 {
			rows = append(rows, buttons)
		}
	}
	if g.Query.Title != "" && g.Query.Author != "" && source != "wiki" {
		rows.add("Искать только по названию", "bytitle"+key)
	}
	if g.Query.ISBN != "" && g.Query.Title != "" && source != "wiki" {
		rows.add("По ISBN "+g.Query.ISBN, "byisbn"+key)
	}
	if source == "wiki" {
		text += "\n\nWikidata ищет по названию. Изображение может быть иллюстрацией. Для другого поиска пришлите новое название."
	} else {
		text += "\n\nДля другого поиска пришлите название, ISBN или текст вида «Дюна | Герберт»."
	}
	rows = append(rows, []Button{{"← Назад", "coverback" + key}, {"Загрузить свою", "cover" + key}})
	return text, rows, nil
}

func (r Rows) keyboard() ([][]Params, string) {
	var preview string
	keyboard := make([][]Params, 0, len(r))
	for _, row := range r {
		buttons := make([]Params, 0, len(row))
		for _, button := range row {
			p := Params{"text": button.Label}
			kind, value, _ := strings.Cut(button.Data, ":")
			switch kind {
			case "preview":
				address := imageURL(value, true)
				if address == "" {
					continue
				}
				preview = imageURL(value, false)
				p["url"] = address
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
