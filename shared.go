package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

func (c *chat) libraryScope() string {
	pair := mtwire.Read[mtwire.Pair](c.cfg.mtDir(), "pair.json")
	if pair.Key == "" || pair.Owner != c.cfg.Users[0] || pair.Peer <= 0 || pair.Binding != c.cfg.mtBinding() {
		return ""
	}
	return fmt.Sprintf("%s:%d", c.cfg.scope(), pair.Peer)
}
func (c *chat) openLibrary(query string) (string, Rows, error) {
	if !c.cfg.family() || !c.cfg.Family.Search {
		return "", nil, stale
	}
	scope := c.libraryScope()
	if scope == "" {
		return "Владелец ещё не подключил общий аккаунт в LuCI. Можно прикрепить готовую книгу.", Rows{home}, nil
	}
	c.reset()
	c.p.Z = &zSession{Shared: true, Scope: scope}
	if query != "" {
		return c.familyQuery(Message{Text: query})
	}
	return c.sharedPage("")
}
func (c *chat) familyQuery(m Message) (string, Rows, error) {
	z := c.p.Z
	if !c.cfg.Family.Search || z == nil || !z.Shared || z.Scope == "" || z.Scope != c.libraryScope() {
		return "", nil, stale
	}
	if m.Origin != nil || !mtwire.ValidSearch(strings.TrimSpace(m.Text)) || len([]rune(m.Text)) > 190 {
		return c.sharedPage("Нужно название, автор или ISBN одной строкой. Команды, ссылки и пересланные сообщения не принимаются.")
	}
	*z = zSession{Shared: true, Scope: z.Scope, Query: fieldText(m.Text, 190), Format: z.Format, Russian: z.Russian}
	return c.sharedPage("")
}
func (z *zSession) term() string {
	q := z.Query
	if z.Russian {
		q += " russian"
	}
	if z.Format != "" {
		q += " " + z.Format
	}
	return q
}
func (c *chat) sharedPage(warning string) (string, Rows, error) {
	z := c.p.Z
	c.p.Nonce = nonce()
	key := "shared:" + c.p.Nonce + ":"
	title := "📚 Общая библиотека"
	if warning != "" {
		title += "\n\n" + warning
	}
	var rows Rows
	if z.Busy != "" {
		return title + "\n\n" + z.Busy + "\nВозврат в меню не отменит уже начатое скачивание. Готовая книга появится в /queue.", Rows{home}, nil
	}
	if z.Selected > 0 && z.Selected <= len(z.Books) {
		b := z.Books[z.Selected-1]
		title += "\n\n" + b.Title + "\n" + b.Author + "\n" + b.Details
		var star, received int
		_ = c.QueryRow("SELECT starred FROM family_books WHERE scope=? AND command=?", z.Scope, b.Command).Scan(&star)
		if c.cfg.Family.History {
			_ = c.QueryRow("SELECT count(*) FROM family_downloads d JOIN jobs j ON j.id=d.job_id WHERE d.scope=? AND d.command=? AND j.state='accepted'", z.Scope, b.Command).Scan(&received)
		}
		label := "Скачать книгу"
		if received > 0 {
			title += "\n\nЭто издание уже отправляли на Kindle."
			label = "Скачать ещё раз"
		}
		rows.add(label, key+"book")
		fav := "☆ В общее избранное"
		if star == 1 {
			fav = "★ Убрать из общего избранного"
		}
		rows.add(fav, key+"favorite")
		rows.add("← Издания", key+"list")
	} else if len(z.Books) > 0 {
		title += "\n\nВыберите издание"
		for i, b := range z.Books {
			title += fmt.Sprintf("\n\n%d. %s · %s\n%s", i+1, b.Title, b.Author, b.Details)
			rows.add(fmt.Sprintf("%d · %s", i+1, fieldText(b.Title+" "+b.Details, 45)), key+strconv.Itoa(i))
		}
		var nav []Button
		if z.Page.Prev {
			nav = append(nav, Button{"← Предыдущая", key + "prev"})
		}
		if z.Page.Next {
			nav = append(nav, Button{"Следующая →", key + "next"})
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		rows.add("Новый поиск", key+"new")
	} else {
		title += "\n\nПришлите название, автора или ISBN. Запрос отправится с общего аккаунта после нажатия «Искать»."
		if c.cfg.Family.Queries {
			title += " История запросов доступна группе."
		}
		if z.Query != "" {
			title += "\n\n" + z.term()
			rows.add("🔎 Искать", key+"search")
			lang := "Язык · любой"
			if z.Russian {
				lang = "Язык · русский"
			}
			rows.add(lang, key+"language")
			var formats []Button
			for _, format := range []string{"any", "epub", "fb2", "pdf", "mobi"} {
				label := strings.ToUpper(format)
				if format == "any" {
					label = "Все"
				}
				if format == z.Format || format == "any" && z.Format == "" {
					label = "✓ " + label
				}
				formats = append(formats, Button{label, key + format})
			}
			rows = append(rows, formats)
		}
	}
	var remaining string
	if c.QueryRow("SELECT remaining FROM family_status WHERE scope=? AND updated>?", z.Scope, time.Now().Unix()-3600).Scan(&remaining) == nil {
		title += "\n\nПоследний остаток от Z-Library · " + remaining
	}
	if c.cfg.Family.Daily > 0 {
		var used int
		_ = c.QueryRow("SELECT count(*) FROM family_downloads WHERE scope=? AND uid=? AND created>?", z.Scope, c.uid, time.Now().Unix()-86400).Scan(&used)
		title += fmt.Sprintf("\nВаши запросы на скачивание за 24 ч · %d из %d", used, c.cfg.Family.Daily)
	}
	return title, append(rows, home), nil
}
func (c *chat) familyClick(op, a, b string, page int) (string, Rows, error) {
	f := c.cfg.Family
	if !c.cfg.family() {
		return "", nil, stale
	}
	if op == "history" && f.History {
		return c.familyList(op, page)
	}
	if !f.Search {
		return "", nil, stale
	}
	switch op {
	case "library":
		return c.openLibrary("")
	case "queries", "stars":
		return c.familyList(op, page)
	}
	z := c.p.Z
	if z == nil || !z.Shared || a != c.p.Nonce || z.Scope == "" || z.Scope != c.libraryScope() || z.Busy != "" {
		return "", nil, stale
	}
	switch b {
	case "new":
		return c.openLibrary("")
	case "language":
		z.Russian = !z.Russian
	case "any", "epub", "fb2", "pdf", "mobi":
		z.Format = b
		if b == "any" {
			z.Format = ""
		}
	case "search", "prev", "next", "book":
		return c.dispatch(b)
	case "favorite":
		if z.Selected < 1 || z.Selected > len(z.Books) {
			return "", nil, stale
		}
		book := z.Books[z.Selected-1]
		data, _ := json.Marshal(book)
		_, err := c.Exec("INSERT INTO family_books(scope,command,data,starred) VALUES(?,?,?,1) ON CONFLICT(scope,command) DO UPDATE SET starred=1-starred,data=excluded.data", z.Scope, book.Command, string(data))
		if err != nil {
			return "", nil, err
		}
	case "list":
		z.Selected = 0
	default:
		i, err := strconv.Atoi(b)
		if err != nil || i < 0 {
			return "", nil, stale
		}
		if i < len(z.Keys) && f.Queries {
			return c.openLibrary(z.Keys[i])
		}
		if i >= len(z.Books) {
			return "", nil, stale
		}
		z.Selected = i + 1
	}
	return c.sharedPage("")
}
func (c *chat) familyList(kind string, page int) (string, Rows, error) {
	f := c.cfg.Family
	c.reset()
	scope := c.libraryScope()
	args := []any{scope}
	z := &zSession{Shared: true, Scope: scope}
	sql, title := "", ""
	switch kind {
	case "history":
		if !f.History {
			return "", nil, stale
		}
		target := c.cfg.Targets[f.Target]
		args = []any{c.cfg.scope(), target.Account, target.Serial}
		sql = `SELECT j.output FROM jobs j JOIN family_jobs f ON f.job_id=j.id WHERE f.scope=? AND j.state='accepted'
 AND json_extract(j.dest,'$.account')=? AND json_extract(j.dest,'$.serial')=? ORDER BY j.id DESC`
		title = "📖 Отправлено в Amazon"
	case "queries":
		if scope == "" {
			return c.openLibrary("")
		}
		if !f.Queries {
			return "", nil, stale
		}
		sql = "SELECT query FROM family_search WHERE scope=? ORDER BY created DESC"
		title = "🕐 Общая история поиска"
		c.p.Z = z
	case "stars":
		if scope == "" {
			return c.openLibrary("")
		}
		sql = "SELECT data FROM family_books WHERE scope=? AND starred=1 ORDER BY rowid DESC"
		title = "⭐ Общие избранные книги"
		c.p.Z = z
	default:
		return "", nil, stale
	}
	dbRows, err := c.Query(sql+" LIMIT 6 OFFSET ?", append(args, page*5)...)
	if err != nil {
		return "", nil, err
	}
	defer dbRows.Close()
	var rows Rows
	more := false
	n := 0
	for dbRows.Next() {
		if n == 5 {
			more = true
			break
		}
		var text string
		if err = dbRows.Scan(&text); err != nil {
			return "", nil, err
		}
		n++
		var label string
		switch kind {
		case "history":
			title += "\n\n" + fieldText(text, 140)
		case "queries":
			z.Keys = append(z.Keys, text)
			label = text
		case "stars":
			var book zBook
			if err = json.Unmarshal([]byte(text), &book); err != nil {
				return "", nil, err
			}
			z.Books = append(z.Books, book)
			label = book.Title + " · " + book.Author
		}
		if label != "" {
			rows.add(fieldText(label, 56), "shared:"+c.p.Nonce+":"+strconv.Itoa(n-1))
		}
	}
	if n == 0 {
		title += "\n\nПока пусто."
	}
	rows.pages(kind, page, more)
	return title, append(rows, home), dbRows.Err()
}

type lookupTask struct {
	uid, event   int64
	scope, nonce string
	req          mtwire.Request
}

func (c *chat) dispatch(action string) (string, Rows, error) {
	z := c.p.Z
	req := mtwire.Request{Action: action, Dir: c.cfg.mtDir(), Owner: c.cfg.Users[0], Limit: c.cfg.Max * mib, Binding: c.cfg.mtBinding()}
	req.Peer = mtwire.Read[mtwire.Pair](req.Dir, "pair.json").Peer
	if z.Scope != fmt.Sprintf("%s:%d", c.cfg.scope(), req.Peer) {
		return "", nil, stale
	}
	switch action {
	case "search":
		req.Query = z.term()
		if z.Query == "" || !mtwire.ValidSearch(req.Query) {
			return "", nil, stale
		}
		if c.cfg.Family.Queries {
			var raw string
			var cached zSession
			if c.QueryRow("SELECT payload FROM family_search WHERE scope=? AND query=? AND created>?", z.Scope, req.Query, time.Now().Unix()-300).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &cached) == nil && len(cached.Books) > 0 {
				z.Page, z.Books = cached.Page, cached.Books
				return c.sharedPage("Результаты из кэша за последние 5 минут.")
			}
		}
	case "next", "prev":
		if action == "next" && !z.Page.Next || action == "prev" && !z.Page.Prev {
			return "", nil, stale
		}
		req.Page = z.Page
	case "book":
		if z.Selected < 1 || z.Selected > len(z.Books) {
			return "", nil, stale
		}
		req.Query = z.Books[z.Selected-1].Command
		if !mtwire.ValidCommand(req.Query) {
			return "", nil, stale
		}
	}
	if _, loaded := c.pending.LoadOrStore(c.uid, true); loaded {
		return c.sharedPage("Ваш предыдущий запрос ещё обрабатывается.")
	}
	if !c.tryTask() {
		c.pending.Delete(c.uid)
		return c.sharedPage("Очередь поиска заполнена. Повторите позже.")
	}
	z.Busy = "Ищу издания…"
	if action == "book" {
		z.Busy = "Получаю книгу на NanoPi…"
	}
	text, rows, err := c.sharedPage("")
	t := lookupTask{c.uid, c.event, z.Scope, c.p.Nonce, req}
	bot, ctx := c.Bot, c.ctx
	c.tasks.Go(func() { defer func() { <-bot.slots; bot.pending.Delete(t.uid) }(); bot.doLookup(ctx, t) })
	return text, rows, err
}
func (s *Store) tryTask() bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}
func (b *Bot) doLookup(ctx context.Context, t lookupTask) {
	// The poller saves the progress panel while holding this chat's lock.
	// Never keep a chat locked during a network operation.
	unlock := b.lockPanel(t.uid)
	p, e := b.prefs(t.uid)
	unlock()
	if e != nil || p.Nonce != t.nonce {
		return
	}
	res, draft, err := b.fetch(ctx, t)
	if ctx.Err() != nil || !b.allowed(ctx, t.uid) {
		return
	}
	defer b.lockPanel(t.uid)()
	p, e = b.prefs(t.uid)
	if e != nil || p.Nonce != t.nonce || p.Z == nil || p.Z.Scope != t.scope {
		return
	}
	c := &chat{b, ctx, t.uid, t.event, p}
	z := c.p.Z
	z.Busy = ""
	var text string
	var rows Rows
	switch {
	case err != nil:
		text, rows, e = c.sharedPage(err.Error())
	case draft > 0:
		text, rows, e = c.classify(draft)
	default:
		z.Books, z.Page, z.Selected = zResults(res.Text), res.Page, 0
		if len(z.Books) == 0 {
			text, rows, e = c.sharedPage("Изданий не найдено. Попробуйте другой запрос.")
		} else {
			if b.cfg.Family.Queries && t.req.Action == "search" {
				raw, _ := json.Marshal(zSession{Books: z.Books, Page: z.Page})
				_, _ = b.Exec("INSERT OR REPLACE INTO family_search VALUES(?,?,?,?)", t.scope, t.req.Query, time.Now().Unix(), string(raw))
				_, _ = b.Exec("DELETE FROM family_search WHERE scope=? AND rowid NOT IN (SELECT rowid FROM family_search WHERE scope=? ORDER BY created DESC LIMIT 100)", t.scope, t.scope)
			}
			text, rows, e = c.sharedPage("")
		}
	}
	if e != nil {
		text, rows = e.Error(), Rows{queueButton, home}
	}
	_ = c.present(text, rows)
}
func (b *Bot) fetch(ctx context.Context, t lookupTask) (mtwire.Response, int64, error) {
	var res mtwire.Response
	release, err := b.acquire(ctx)
	if err != nil {
		return res, 0, err
	}
	defer release()
	c := chat{Bot: b}
	if p, e := b.prefs(t.uid); e != nil || p.Nonce != t.nonce {
		return res, 0, stale
	}
	if !b.cfg.Family.Search || t.scope == "" || t.scope != c.libraryScope() || !b.allowed(ctx, t.uid) {
		return res, 0, errGroup
	}
	if !enoughMemory(128) {
		return res, 0, errors.New("Недостаточно памяти. Повторите позже.")
	}
	if t.req.Action == "book" {
		// Reserve once before contacting the remote service. A timeout may
		// still have consumed a download there, so never retry automatically.
		now := time.Now().Unix()
		r, e := b.Exec(`INSERT OR IGNORE INTO family_downloads(scope,event,uid,command,created)
 SELECT ?,?,?,?,? WHERE ?=0 OR (SELECT count(*) FROM family_downloads WHERE scope=? AND uid=? AND created>?)<?`,
			t.scope, t.event, t.uid, t.req.Query, now, b.cfg.Family.Daily, t.scope, t.uid, now-86400, b.cfg.Family.Daily)
		if e != nil {
			return res, 0, e
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return res, 0, errors.New("Достигнут лимит за 24 часа или команда уже отправлена.")
		}
	}
	var draft int64
	res, err = b.remote(ctx, t.req, func(name string, size int64, stream io.Reader) error {
		if !b.allowed(ctx, t.uid) {
			return errGroup
		}
		var e error
		draft, e = b.enqueue(t.uid, t.event, Choice{}, name, size, func(out io.Writer) error {
			_, e := io.CopyBuffer(out, stream, make([]byte, 64<<10))
			return e
		})
		return e
	})
	if err != nil {
		return res, 0, err
	}
	if draft > 0 {
		_, _ = b.Exec("UPDATE family_downloads SET job_id=? WHERE scope=? AND event=?", draft, t.scope, t.event)
	}
	if res.Remaining != "" {
		_, _ = b.Exec("INSERT OR REPLACE INTO family_status VALUES(?,?,?)", t.scope, res.Remaining, time.Now().Unix())
	}
	return res, draft, nil
}
