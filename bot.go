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
	c.p.Gallery, c.p.Z = nil, nil
	c.p.WaitCover = false
	c.p.Choice = Choice{}
	c.p.Draft = 0
	c.p.Kind = ""
	c.p.Spread, c.p.Direction = "", ""
	c.p.Nonce = nonce()
}
func (c *chat) command(cmd string) (string, Rows, error) {
	c.p.Gallery, c.p.Z = nil, nil
	if cmd == "/zlib" || strings.HasPrefix(cmd, "/zlib ") {
		if c.cfg.family() {
			return c.openLibrary(strings.TrimSpace(strings.TrimPrefix(cmd, "/zlib")))
		}
		return c.zOpen(strings.TrimSpace(strings.TrimPrefix(cmd, "/zlib")))
	}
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
		if c.cfg.family() {
			return c.familyMenu(limit, r)
		}
		r.add("📚 Поиск в Z-Library", "zlib")
		r = append(r, []Button{{"📂 Файлы NanoPi", "inbox:0"}, {"📋 Очередь", "queue:0"}}, []Button{{"📊 NanoPi", "stats"}, {"Помощь", "help"}})
		return fmt.Sprintf("Отправить на Kindle\n\nПрикрепите файл как документ. Для манги и комиксов можно настроить развороты.\n\nВход до %d МиБ · в Amazon до 200 МБ.", limit), r, nil
	case "/queue":
		return c.queue(0)
	case "/inbox":
		return c.inbox(0, "")
	case "/stats":
		if c.cfg.family() && !c.cfg.owner(c.uid) {
			return "", nil, stale
		}
		return c.stats(), Rows{{{"Обновить", "stats"}}, home}, nil
	case "/id":
		return fmt.Sprintf("Ваш Telegram ID — %d", c.uid), Rows{home}, nil
	case "/help":
		if c.cfg.family() {
			return "Прикрепите книгу документом или выберите поиск в меню. Участники группы видят общую историю, если она включена. Черновики и очередь видны только вам.\n\n/start — открыть меню\n/queue — мои задания\n/cancel — удалить текущий черновик", Rows{queueButton, home}, nil
		}
		return "Прикрепите книгу документом в этом чате. После выбора формата можно найти обложку в книжных каталогах или прикрепить свою. Кнопка с названием Kindle отправляет файл. Звезда закрепляет устройство в начале списка.\n\n/start — вернуть меню в конец чата\n/zlib — поиск через персонального бота Z-Library\n/queue — черновики, история и повтор\n/inbox — выбрать файл на NanoPi\n/stats — ресурсы NanoPi\n/cancel — удалить текущий черновик", Rows{queueButton, home}, nil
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
	text := fmt.Sprintf("Что вы загрузили?\n\n%s\n%s · %.2f МиБ", name, strings.ToUpper(extension(name)), float64(size)/mib)
	return text, Rows{
		{{"📖 Книга", "kind:" + key + ":book"}, {"Манга", "kind:" + key + ":manga"}, {"Комикс", "kind:" + key + ":comic"}},
		{{"Отменить", "cancel:" + key}},
	}, nil
}

func (c *chat) selection(mode string) (Button, error) {
	name, size, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return Button{}, e
	}
	for _, o := range c.cfg.question(name, size, c.p.Kind, c.p.Spread, c.p.Direction).Formats {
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
	c.p.Gallery = nil
	c.p.Choice = Choice{Mode: mode}
	c.p.Nonce = nonce()
	name, _, e := c.draft(c.uid, c.p.Draft)
	if e != nil {
		return "", nil, e
	}
	var r Rows
	cover := ""
	if coverAllowed(name, mode) {
		has, err := c.hasCover(c.uid, c.p.Draft)
		if err != nil {
			return "", nil, err
		}
		if mode == "cover" && !has {
			return c.coverPrompt("")
		}
		r.add("🔎 Найти обложку · все каталоги", "lookup:"+c.p.Nonce)
		if has {
			cover = "\nОбложка · своя"
			r = append(r, []Button{{"Заменить обложку", "cover:" + c.p.Nonce}, {"Убрать", "uncover:" + c.p.Nonce}})
		} else {
			r.add("🖼 Своя обложка", "cover:"+c.p.Nonce)
		}
	}
	if c.cfg.family() && c.cfg.Family.History {
		d := c.cfg.Targets[c.cfg.Family.Target]
		var previous int
		if c.QueryRow(`SELECT count(*) FROM jobs j JOIN family_jobs f ON f.job_id=j.id
 WHERE f.scope=? AND j.source=? AND j.state='accepted' AND json_extract(j.dest,'$.account')=? AND json_extract(j.dest,'$.serial')=?`, c.cfg.scope(), name, d.Account, d.Serial).Scan(&previous) == nil && previous > 0 {
			cover += "\nФайл с таким именем уже отправляли на семейный Kindle."
		}
	}
	targets := slices.Sorted(maps.Keys(c.cfg.Targets))
	if c.cfg.family() {
		targets = slices.DeleteFunc(targets, func(key string) bool { return !c.cfg.canTarget(c.uid, key) })
		slices.SortStableFunc(targets, func(a, b string) int {
			if a == b {
				return 0
			}
			if a == c.cfg.Family.Target {
				return -1
			}
			if b == c.cfg.Family.Target {
				return 1
			}
			return 0
		})
	}
	for _, fav := range []bool{true, false} {
		for _, target := range targets {
			if c.favorite(target) != fav {
				continue
			}
			icon := "☆"
			if fav {
				icon = "⭐"
			}
			row := []Button{{"Отправить · " + c.cfg.Targets[target].Label, "send:" + c.p.Nonce + ":" + target}}
			if len(targets) > 1 || !c.cfg.family() {
				row = append(row, Button{icon, "star:" + c.p.Nonce + ":" + target})
			}
			r = append(r, row)
		}
	}
	r = append(r, []Button{{"← Формат", "back:" + c.p.Nonce}, {"Отменить", "cancel:" + c.p.Nonce}})
	if c.cfg.family() && len(targets) == 1 {
		return "Отправить на Kindle\n\n" + name + " · " + option.Label + cover, r, nil
	}
	return "Куда отправить?\n\n" + name + "\n" + kinds[c.p.Kind] + " · " + option.Label + layoutSummary(mode) + cover + "\n\n☆ закрепляет Kindle в начале списка.", r, nil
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
	case "library", "history", "queries", "stars", "shared":
		return c.familyClick(op, a, b, page)
	case "zlib":
		if c.cfg.family() {
			return c.openLibrary("")
		}
		return c.zOpen("")
	case "z":
		if c.cfg.family() || c.p.Z == nil || a != c.p.Nonce {
			return "", nil, stale
		}
		return c.zAction(b)
	case "home":
		return c.command("/start")
	case "stats", "help":
		return c.command("/" + op)
	case "queue":
		c.p.Gallery, c.p.Z = nil, nil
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
		return c.ask()
	case "kind":
		c.p.Kind, c.p.Spread, c.p.Direction = b, "", ""
		return c.ask()
	case "spread":
		c.p.Spread, c.p.Direction = b, ""
		return c.ask()
	case "direction":
		c.p.Direction = b
		return c.ask()
	case "layoutback":
		if c.p.Direction != "" {
			c.p.Direction = ""
		} else {
			c.p.Spread = ""
		}
		return c.ask()
	case "format":
		return c.devices(b)
	case "lookup", "catalog", "bytitle", "byisbn", "browse", "pickcover":
		return c.coverAction(op, b)
	case "cover":
		return c.coverPrompt("")
	case "coverback":
		if c.p.Choice.Mode == "cover" {
			has, err := c.hasCover(c.uid, c.p.Draft)
			if err != nil {
				return "", nil, err
			}
			if !has {
				return c.ask()
			}
		}
		return c.devices(c.p.Choice.Mode)
	case "uncover":
		if e := c.setCover(c.uid, c.p.Draft, nil); e != nil {
			return "", nil, e
		}
		if c.p.Choice.Mode == "cover" {
			return c.ask()
		}
		return c.devices(c.p.Choice.Mode)
	case "star", "send":
		if !c.cfg.canTarget(c.uid, b) {
			return "", nil, stale
		}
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
	if c.cfg.family() && !c.cfg.owner(c.uid) && !c.cfg.Family.Inbox {
		return "", nil, stale
	}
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
