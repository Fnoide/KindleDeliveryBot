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
func (b *Bot) handle(ctx context.Context, u Update) error {
	m := u.Message
	id := m.From.ID
	if q := u.Callback; q != nil {
		m = q.Message
		id = q.From.ID
	}
	if m.Chat.Type != "private" || id != m.Chat.ID {
		return nil
	}
	if !slices.Contains(b.cfg.Users, id) {
		if m.Text == "/id" {
			return b.api.send(ctx, id, fmt.Sprintf("Ваш Telegram ID — %d", id), nil)
		}
		return nil
	}
	if q := u.Callback; q != nil {
		_ = b.api.call(ctx, "answerCallbackQuery", Params{"callback_query_id": q.ID}, nil)
	}
	p, e := b.prefs(id)
	if e != nil {
		return e
	}
	c := &chat{b, ctx, id, u.ID, p}
	var text string
	var rows Rows
	if q := u.Callback; q != nil {
		text, rows, e = c.click(q.Data)
	} else if d := m.Document; d != nil {
		if c.p.Choice.Mode == "" {
			e = errChoose
		} else if b.cfg.Local == "" && d.Size > 20*mib {
			e = errors.New("Лимит Telegram 20 МБ. Загрузите файл в LuCI → KindleDeliveryBot или используйте /inbox.")
		} else {
			if d.Size == 0 {
				var info Doc
				e = b.api.call(ctx, "getFile", Params{"file_id": d.ID}, &info)
				d.Size = info.Size
			}
			if e == nil {
				text, rows, e = c.accept(d.Name, d.Size, func(w io.Writer) error { return b.api.download(ctx, *d, w) })
			}
		}
	} else {
		text, rows, e = c.command(strings.TrimSpace(m.Text))
	}
	if e != nil {
		text = e.Error()
		rows = Rows{home}
	}
	if err := b.save(id, c.p); err != nil {
		return err
	}
	return b.api.send(ctx, id, text, rows)
}

var home = []Button{{"🏠 В начало", "home"}}
var errChoose = errors.New("Выберите получателя и формат через /start.")
var stale = errors.New("Кнопка устарела. Откройте /start.")
var statuses = map[string]string{"pending": "⏳ В очереди", "busy": "⚙ В работе", "failed": "⚠ Ошибка", "sent": "Отправлено ранее", "done": "Доставлено ранее", "accepted": "✅ Принято Send to Kindle", "cancelled": "Отменено"}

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
func (c *chat) command(cmd string) (string, Rows, error) {
	var r Rows
	switch cmd {
	case "/start", "/cancel", "/send":
		c.p = Prefs{Favorites: c.p.Favorites}
		for _, k := range slices.Sorted(maps.Keys(c.p.Favorites)) {
			x := c.p.Favorites[k]
			d, e := c.cfg.dest(x)
			if e != nil {
				d.Label = "Недоступно"
			}
			r = append(r, []Button{{"⭐ " + d.Label + " · " + modes[x.Mode], "fav:" + k}, {"✕", "del:" + k}})
		}
		for _, k := range slices.Sorted(maps.Keys(c.cfg.Targets)) {
			r.add("📚 "+c.cfg.Targets[k].Label, "target:"+k)
		}
		r = append(r, []Button{{"📋 Очередь", "queue:0"}, {"📊 NanoPi", "stats"}, {"Помощь", "help"}})
		return "Куда отправить книгу?\n⭐ — избранное. ✕ удаляет маршрут.", r, nil
	case "/queue":
		return c.queue(0)
	case "/inbox":
		return c.inbox(0, "")
	case "/stats":
		return c.stats(), Rows{{{"Обновить", "stats"}}, home}, nil
	case "/id":
		return fmt.Sprintf("Ваш Telegram ID — %d", c.uid), Rows{home}, nil
	case "/help":
		return "/start — выберите Kindle и формат. Можно добавить выбор в избранное ⭐. Отправьте книгу как документ. Для больших файлов используйте LuCI.\n/inbox — выбрать файл с NanoPi\n/queue — история и повтор\n/stats — ресурсы NanoPi\n/cancel — сбросить выбор", Rows{home}, nil
	}
	return "", nil, errChoose
}
func (c *chat) choose(x Choice) (string, Rows, error) {
	d, e := c.cfg.dest(x)
	if e != nil {
		return "", nil, e
	}

	c.p.Choice = x
	c.p.Nonce = nonce()
	var r Rows
	for _, m := range []string{"auto", "keep", "comic", "manga", "epub", "mangaepub"} {
		r.add(modes[m], "mode:"+c.p.Nonce+":"+m)
	}
	return d.Label + "\nАвто оставляет страницы архивов целыми в PDF. Для разворотов CBZ, CBR, CB7 выберите порядок половин. MOBI, AZW3 и KFX → EPUB в «Авто». Лимит результата 200 МБ.", append(r, home), nil
}
func (c *chat) ready() (string, Rows, error) {
	x := c.p.Choice
	d, e := c.cfg.dest(x)
	if e != nil {
		return "", nil, e
	}
	c.p.Nonce = nonce()

	var r Rows
	if !slices.Contains(slices.Collect(maps.Values(c.p.Favorites)), x) {
		r.add("⭐ В избранное", "save:"+c.p.Nonce)
	}
	r = append(r, []Button{{"📂 Из inbox", "inbox:0"}, {"📋 Очередь", "queue:0"}}, home)
	limit := c.cfg.Max
	if c.cfg.Local == "" {
		limit = min(limit, 20)
	}
	return fmt.Sprintf("%s · %s\nПришлите книгу документом до %d МБ или загрузите через LuCI или /inbox.", d.Label, modes[x.Mode], limit), r, nil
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
	case "target":
		return c.choose(Choice{Target: a})
	case "mode":
		if a != "" && a == c.p.Nonce && modes[b] != "" {
			c.p.Choice.Mode = b
			return c.ready()
		}
	case "save":
		if a == c.p.Nonce && c.p.Choice.Mode != "" {
			if len(c.p.Favorites) >= 12 {
				return "", nil, errors.New("В избранном уже 12 маршрутов.")
			}
			if !slices.Contains(slices.Collect(maps.Values(c.p.Favorites)), c.p.Choice) {
				c.p.Favorites[nonce()] = c.p.Choice
			}
			return "⭐ Сохранено. Можно прислать книгу.", Rows{home}, nil
		}
	case "fav":
		if x, ok := c.p.Favorites[a]; ok {
			c.p.Choice = x
			return c.ready()
		}
	case "del":
		delete(c.p.Favorites, a)
		return c.command("/start")
	case "queue":
		return c.queue(page)
	case "inbox":
		return c.inbox(page, "")
	case "pick":
		if a == c.p.Nonce && b != "" {
			return c.inbox(0, b)
		}
	case "stop", "retry":
		id, e := strconv.ParseInt(a, 10, 64)
		if e != nil {
			break
		}
		if e = c.change(c.uid, id, op == "stop"); e != nil {
			return "", nil, e
		}
		return c.queue(0)
	}
	return "", nil, stale
}
func (c *chat) accept(name string, size int64, copyFile func(io.Writer) error) (string, Rows, error) {
	if c.p.Choice.Mode == "" {
		return "", nil, errChoose
	}
	id, e := c.enqueue(c.uid, c.event, c.p.Choice, name, size, copyFile)
	if e != nil {
		return "", nil, e
	}
	d, _ := c.cfg.dest(c.p.Choice)
	return fmt.Sprintf("В очереди #%d · %s\n%s · %s\nМожно прислать ещё книгу.", id, name, d.Label, modes[c.p.Choice.Mode]), Rows{{{"📋 Очередь", "queue:0"}}, home}, nil
}
func (c *chat) inbox(page int, pick string) (string, Rows, error) {
	if c.p.Choice.Mode == "" {
		return "", nil, errChoose
	}
	d, e := c.cfg.dest(c.p.Choice)
	if e != nil {
		return "", nil, e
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
	return title + "\n" + d.Label + " · " + modes[c.p.Choice.Mode], append(r, home), nil
}
func (c *chat) queue(page int) (string, Rows, error) {
	rows, e := c.Query("SELECT "+columns+" FROM jobs WHERE uid=? ORDER BY state IN ('busy','failed','pending') DESC,id DESC LIMIT 6 OFFSET ?", c.uid, page*5)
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
		if j.State == "failed" || j.State == "pending" {
			r = append(r, []Button{{"↻ Повторить #" + id, "retry:" + id}, {"Отменить #" + id, "stop:" + id}})
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "Заданий пока нет.")
	}
	r.pages("queue", page, more)
	r.add("Обновить", "queue:"+strconv.Itoa(page))
	return strings.Join(lines, "\n\n"), append(r, home), rows.Err()
}
