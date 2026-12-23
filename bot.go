package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type Bot struct {
	*Store
	api *Telegram
}
type chat struct {
	*Bot
	ctx        context.Context
	uid, event int64
	p          Prefs
}

func nonce() string { return rand.Text()[:10] }

var home = []Button{{"🏠 В начало", "home"}}
var stale = errors.New("Кнопка устарела. Откройте /start.")
var statuses = map[string]string{"draft": "Выберите формат", "pending": "⏳ В очереди", "busy": "⚙ В работе", "failed": "⚠ Ошибка", "sent": "Отправлено ранее", "done": "Доставлено ранее", "accepted": "✅ Принято Send to Kindle", "cancelled": "Отменено"}

func (r *Rows) add(title, data string) { *r = append(*r, []Button{{title, data}}) }
func (r *Rows) pages(prefix string, page int, more bool) {
	var row []Button
	if page > 0 {
		row = append(row, Button{"←", prefix + ":" + strconv.Itoa(page-1)})
	}
	if more {
		row = append(row, Button{"→", prefix + ":" + strconv.Itoa(page+1)})
	}
	if len(row) > 0 {
		*r = append(*r, row)
	}
}

var queueButton = []Button{{"📋 Очередь", "queue:0"}}
var kinds = map[string]string{"book": "Книга", "manga": "Манга", "comic": "Комикс"}

func (c *chat) reset() {
	c.p.Choice = Choice{}
	c.p.Draft = 0
	c.p.Kind = ""
	c.p.Nonce = nonce()
}
func (c *chat) command(cmd string) (string, Rows, error) {
	var r Rows
	switch cmd {
	case "/start", "/send", "/cancel":
		if cmd == "/cancel" && c.p.Draft != 0 {
			if err := c.change(c.uid, c.p.Draft, true); err != nil {
				return "", nil, err
			}
		}
		c.reset()
		var id int64
		if e := c.QueryRow("SELECT id FROM jobs WHERE uid=? AND state='draft' ORDER BY id LIMIT 1", c.uid).Scan(&id); e == nil {
			r.add(fmt.Sprintf("Продолжить загрузку #%d", id), fmt.Sprintf("resume:%d", id))
		}
		limit := c.cfg.Max
		if c.cfg.Local == "" {
			limit = min(limit, 20)
		}
		r = append(r, []Button{{"📂 Файлы NanoPi", "inbox:0"}, {"📋 Очередь", "queue:0"}}, []Button{{"📊 NanoPi", "stats"}, {"Помощь", "help"}})
		return fmt.Sprintf("Отправить на Kindle\n\nПрикрепите файл как документ. Затем выберите тип издания, формат и Kindle.\n\nВход до %d МиБ · в Amazon до 200 МБ.", limit), r, nil
	case "/queue":
		return c.queue(0)
	case "/inbox":
		return c.inbox(0, "")
	case "/stats":
		return c.stats(), Rows{{{"Обновить", "stats"}}, home}, nil
	case "/id":
		return fmt.Sprintf("Ваш Telegram ID — %d", c.uid), Rows{home}, nil
	case "/help":
		return "Прикрепите книгу документом в этом чате. Бот предложит подходящие форматы. Кнопка с названием Kindle отправляет файл. Звезда закрепляет устройство в начале списка.\n\n/queue — черновики, история и повтор\n/inbox — выбрать файл на NanoPi\n/stats — ресурсы NanoPi\n/cancel — удалить текущий черновик", Rows{queueButton, home}, nil
	}
	return "Прикрепите книгу, мангу или комикс как документ.", Rows{queueButton, home}, nil
}

func (c *chat) accept(name string, size int64, copyFile func(io.Writer) error) (string, Rows, error) {
	id, e := c.enqueue(c.uid, c.event, Choice{}, name, size, copyFile)
	if e != nil {
		return "", nil, e
	}
	return c.classify(id)
}
func (c *chat) classify(id int64) (string, Rows, error) {
	name, size, e := c.draft(c.uid, id)
	if e != nil {
		return "", nil, e
	}
	c.reset()
	c.p.Draft = id
	key := c.p.Nonce
	text := fmt.Sprintf("1 из 3 · Что вы загрузили?\n\n%s\n%s · %.2f МиБ", name, strings.ToUpper(extension(name)), float64(size)/mib)
	return text, Rows{
		{{"📖 Книга", "kind:" + key + ":book"}, {"Манга", "kind:" + key + ":manga"}, {"Комикс", "kind:" + key + ":comic"}},
		{{"Отменить", "cancel:" + key}},
	}, nil
}

// Button labels describe the actual output. Legacy modes stay internal and
// remain readable for jobs and favorites created before the file-first flow.
func (c Config) formats(name, kind string, size int64) []Button {
	ext := extension(name)
	if kinds[kind] == "" {
		return nil
	}
	if in(ext, comics) {
		options := []Button{{"PDF · целые страницы", "auto"}}
		switch kind {
		case "manga":
			options = append(options, Button{"PDF · справа налево", "manga"}, Button{"EPUB · справа налево", "mangaepub"})
		case "comic":
			options = append(options, Button{"PDF · слева направо", "comic"}, Button{"EPUB · слева направо", "epub"})
		}
		return options
	}
	var options []Button
	if in(ext, amazon) && size <= amazonLimit {
		options = append(options, Button{strings.ToUpper(ext) + " · исходный файл", "keep"})
	}
	if in(ext, "fb2 fbz fb2.zip mobi azw3 kfx txt") || c.Image != "" && ext != "epub" && ext != "pdf" {
		options = append(options, Button{"EPUB · преобразовать", "epub"})
	}
	return options
}
func (c *chat) formats(kind string) (string, Rows, error) {
	name, size, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	if kinds[kind] == "" {
		return "", nil, stale
	}
	c.p.Kind = kind
	c.p.Choice = Choice{}
	c.p.Nonce = nonce()
	options := c.cfg.formats(name, kind, size)
	var r Rows
	for _, o := range options {
		r.add(o.Label, "format:"+c.p.Nonce+":"+o.Data)
	}
	hint := formatHint(name, kind, size, options)
	r = append(r, []Button{{"← Тип издания", "again:" + c.p.Nonce}, {"Отменить", "cancel:" + c.p.Nonce}})
	return "2 из 3 · Выберите формат\n\n" + name + " · " + kinds[kind] + "\n\n" + hint, r, nil
}

func formatHint(name, kind string, size int64, options []Button) string {
	hint := "Amazon принимает этот формат. Можно отправить файл как есть."
	ext := extension(name)
	switch {
	case len(options) == 0:
		hint = "Для этого формата нужен Calibre. Подключите его в LuCI или загрузите EPUB или PDF."
		if in(ext, amazon) && size > amazonLimit {
			hint = errTooBig.Error()
		}
	case in(ext, comics):
		hint = "В PDF с целыми страницами на каждом листе будет одно изображение."
		if kind != "book" {
			hint += " Варианты с направлением чтения делят все горизонтальные изображения пополам. Выбирайте их только для разворотов. Для NanoPi с 1 ГБ лучше PDF."
		}
	case in(ext, "mobi azw3 kfx"):
		hint = "Amazon не принимает этот формат напрямую. Можно преобразовать файл без DRM в EPUB. Сложная вёрстка может измениться."
	case !in(ext, amazon):
		hint = "Для Send to Kindle подготовлю EPUB. На ридере можно будет менять размер шрифта."
	case ext == "txt" && size <= amazonLimit:
		hint = "Можно передать текст напрямую или собрать книгу в EPUB."
	case size > amazonLimit:
		hint = "Исходник превышает 200 МБ. После преобразования бот проверит размер снова."
	}
	return hint
}
func (c *chat) selection(mode string) (Button, error) {
	name, size, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return Button{}, e
	}
	for _, o := range c.cfg.formats(name, c.p.Kind, size) {
		if o.Data == mode {
			return o, nil
		}
	}
	return Button{}, stale
}
func (c *chat) favorite(target string) bool {
	for _, x := range c.p.Favorites {
		if x.Target == target {
			return true
		}
	}
	return false
}
func (c *chat) devices(mode string) (string, Rows, error) {
	option, e := c.selection(mode)
	if e != nil {
		return "", nil, e
	}
	c.p.Choice = Choice{Mode: mode}
	c.p.Nonce = nonce()
	name, _, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	var r Rows
	targets := slices.Sorted(maps.Keys(c.cfg.Targets))
	for _, fav := range []bool{true, false} {
		for _, target := range targets {
			if c.favorite(target) != fav {
				continue
			}
			icon := "☆"
			if fav {
				icon = "⭐"
			}
			r = append(r, []Button{{"Отправить · " + c.cfg.Targets[target].Label, "send:" + c.p.Nonce + ":" + target}, {icon, "star:" + c.p.Nonce + ":" + target}})
		}
	}
	r = append(r, []Button{{"← Формат", "back:" + c.p.Nonce}, {"Отменить", "cancel:" + c.p.Nonce}})
	return "3 из 3 · Куда отправить?\n\n" + name + "\n" + kinds[c.p.Kind] + " · " + option.Label + "\n\n☆ закрепляет Kindle в начале списка.", r, nil
}
func (c *chat) queued(id int64, output string, d Dest) (string, Rows, error) {
	c.reset()
	c.p.Watch = id
	return fmt.Sprintf("#%d · В очереди\n%s\n%s\n\nРезультат появится здесь.", id, output, d.Label), Rows{queueButton, home}, nil
}
func (c *chat) click(data string) (string, Rows, error) {
	op, rest, _ := strings.Cut(data, ":")
	a, b, _ := strings.Cut(rest, ":")
	page, _ := strconv.Atoi(a)
	if page < 0 || page > 1000000 {
		page = 0
	}
	switch op {
	case "home":
		return c.command("/start")
	case "stats", "help":
		return c.command("/" + op)
	case "queue":
		return c.queue(page)
	case "inbox":
		return c.inbox(page, "")
	case "stop", "retry", "resume":
		id, e := strconv.ParseInt(a, 10, 64)
		if e != nil || id <= 0 {
			return "", nil, stale
		}
		if op == "resume" {
			return c.classify(id)
		}
		if e = c.change(c.uid, id, op == "stop"); e != nil {
			return "", nil, e
		}
		if op == "retry" {
			j, e := readJob(c.QueryRow("SELECT "+columns+" FROM jobs WHERE uid=? AND id=?", c.uid, id))
			if e != nil {
				return "", nil, e
			}
			return c.queued(j.ID, j.Output, j.Dest)
		}
		if c.p.Draft == id {
			c.reset()
		}
		return c.queue(0)
	}
	if a == "" || a != c.p.Nonce {
		return "", nil, stale
	}
	if op == "pick" && b != "" {
		return c.inbox(0, b)
	}
	if c.p.Draft == 0 {
		return "", nil, stale
	}
	switch op {
	case "cancel":
		return c.command("/cancel")
	case "again":
		return c.classify(c.p.Draft)
	case "back":
		return c.formats(c.p.Kind)
	case "kind":
		return c.formats(b)
	case "format":
		return c.devices(b)
	case "star", "send":
		x := Choice{Target: b, Mode: c.p.Choice.Mode}
		if _, e := c.selection(x.Mode); e != nil {
			return "", nil, e
		}
		d, e := c.cfg.dest(x)
		if e != nil {
			return "", nil, e
		}
		if op == "star" {
			if c.favorite(b) {
				maps.DeleteFunc(c.p.Favorites, func(_ string, x Choice) bool { return x.Target == b })
			} else {
				c.p.Favorites[nonce()] = Choice{Target: b}
			}
			return c.devices(x.Mode)
		}
		id := c.p.Draft
		output, e := c.submit(c.uid, id, x)
		if e != nil {
			return "", nil, e
		}
		return c.queued(id, output, d)
	}
	return "", nil, stale
}
func (c *chat) inbox(page int, pick string) (string, Rows, error) {
	if pick == "" {
		c.p.Nonce = nonce()
	}
	dir := filepath.Join(c.cfg.Root, "inbox")
	entries, e := os.ReadDir(dir)
	if e != nil {
		return "", nil, e
	}
	var r Rows
	n := 0
	for _, entry := range entries {
		st, e := entry.Info()
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		name := entry.Name()
		if _, e = cleanName(name); e != nil {
			continue
		}
		key := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%d", name, st.Size(), st.ModTime().UnixNano())))[:20]
		if key == pick {
			return c.accept(name, st.Size(), func(w io.Writer) error { return copyLocal(dir, name, w) })
		}
		if n >= 8*page && n < 8*page+8 {
			r.add(name, "pick:"+c.p.Nonce+":"+key)
		}
		n++
	}
	if pick != "" {
		return "", nil, errors.New("Файл изменился или удалён. Откройте /inbox.")
	}
	r.pages("inbox", page, n > 8*page+8)
	title := "Выберите файл"
	if n == 0 {
		title = "В inbox нет книг."
	}
	return title, append(r, home), nil
}
func (c *chat) queue(page int) (string, Rows, error) {
	rows, e := c.Query("SELECT "+columns+" FROM jobs WHERE uid=? ORDER BY state IN ('draft','busy','failed','pending') DESC,id DESC LIMIT 6 OFFSET ?", c.uid, page*5)
	if e != nil {
		return "", nil, e
	}
	defer rows.Close()
	var r Rows
	var lines []string
	more := false
	for rows.Next() {
		if len(lines) == 5 {
			more = true
			break
		}
		j, e := readJob(rows)
		if e != nil {
			return "", nil, e
		}
		id := strconv.FormatInt(j.ID, 10)
		lines = append(lines, strings.TrimSpace("#"+id+" · "+statuses[j.State]+" · "+j.Output+"\n"+j.Dest.Label+"\n"+j.Error))
		if j.State == "draft" {
			r = append(r, []Button{{"Продолжить #" + id, "resume:" + id}, {"Удалить #" + id, "stop:" + id}})
		}
		if j.State == "failed" {
			r = append(r, []Button{{"↻ Повторить #" + id, "retry:" + id}, {"Отменить #" + id, "stop:" + id}})
		} else if j.State == "pending" {
			r.add("Отменить #"+id, "stop:"+id)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "Заданий пока нет.")
	}
	r.pages("queue", page, more)
	r.add("Обновить", "queue:"+strconv.Itoa(page))
	return strings.Join(lines, "\n\n"), append(r, home), rows.Err()
}
