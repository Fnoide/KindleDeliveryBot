package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// All updates and worker notifications for a chat use a single Telegram
// message. A completed job must not replace the next file's buttons.
func (s *Store) lockPanel(uid int64) func() {
	v, _ := s.panels.LoadOrStore(uid, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
func (c *chat) present(text string, rows Rows) error {
	c.p.Text, c.p.Rows = text, rows
	if err := c.save(c.uid, c.p); err != nil {
		return err
	}
	id, e := c.api.panel(c.ctx, c.uid, c.p.Panel, text, rows)
	if e == nil && id != c.p.Panel {
		c.p.Panel = id
		return c.save(c.uid, c.p)
	}
	return e
}

// A successful edit (including "message is not modified") cannot tell us
// whether this menu is still visible to the user. An explicit /start is
// the recovery path. Keep the old panel usable until the new one is saved.
func (c *chat) reopenPanel() error {
	oldID, oldText := c.p.Panel, c.p.Text
	text, rows, err := c.command("/start")
	if err != nil {
		return err
	}
	id, err := c.api.panel(c.ctx, c.uid, 0, text, rows)
	if err != nil {
		return err
	}
	c.p.Panel, c.p.Text, c.p.Rows = id, text, rows
	if err := c.save(c.uid, c.p); err != nil {
		return err
	}
	if oldID > 0 && oldID != id && oldText != "" {
		c.api.retirePanel(c.ctx, c.uid, oldID, oldText)
	}
	return nil
}

func (b *Bot) handle(ctx context.Context, u Update) error {
	m := u.Message
	id := m.From.ID
	if q := u.Callback; q != nil {
		m = q.Message
		id = q.From.ID
	}
	if u.Callback == nil && in(m.Chat.Type, "group supergroup") && b.cfg.owner(id) && strings.Split(strings.TrimSpace(m.Text), "@")[0] == "/group" {
		return b.api.send(ctx, m.Chat.ID, fmt.Sprintf("ID группы для LuCI · %d", m.Chat.ID), nil)
	}
	if m.Chat.Type != "private" || id != m.Chat.ID {
		return nil
	}
	if !b.allowed(ctx, id) {
		if b.cfg.family() {
			if u.Callback != nil {
				return b.api.call(ctx, "answerCallbackQuery", Params{"callback_query_id": u.Callback.ID, "text": errGroup.Error(), "show_alert": true}, nil)
			}
			return b.api.send(ctx, id, errGroup.Error(), nil)
		}
		if u.Callback == nil && m.Text == "/id" {
			return b.api.send(ctx, id, fmt.Sprintf("Ваш Telegram ID — %d", id), nil)
		}
		return nil
	}
	if q := u.Callback; q != nil {
		_ = b.api.call(ctx, "answerCallbackQuery", Params{"callback_query_id": q.ID}, nil)
	}
	defer b.lockPanel(id)()
	p, e := b.prefs(id)
	if e != nil {
		return e
	}
	c := &chat{b, ctx, id, u.ID, p}
	var text string
	var rows Rows
	c.p.Watch = 0
	c.p.WaitCover = false
	if q := u.Callback; q != nil {
		if p.Panel == 0 || p.Panel != m.ID || !slices.ContainsFunc(p.Rows, func(row []Button) bool {
			return slices.ContainsFunc(row, func(b Button) bool { return b.Data == q.Data })
		}) {
			return nil
		}
		text, rows, e = c.click(q.Data)
		if errors.Is(e, stale) && p.Text != "" {
			return nil
		}
	} else if b.cfg.family() && p.Z != nil && p.Z.Shared && m.Document == nil && m.Text != "" && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
		text, rows, e = c.familyQuery(m)
	} else if !b.cfg.family() && m.Document == nil && m.Text != "" && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") && (p.Z != nil || zForward(m)) {
		text, rows, e = c.zInput(m)
	} else if p.Gallery != nil && m.Document == nil && m.Text != "" && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") {
		if m.Origin != nil || strings.ContainsAny(m.Text, "\r\n") || len([]rune(m.Text)) > 260 || strings.Contains(m.Text, "/book_") {
			text, rows, e = c.galleryPage("Для поиска в Open Library введите запрос одной строкой. Для Z-Library откройте /zlib.")
		} else {
			text, rows, e = c.coverAction("requery", m.Text)
		}
	} else if p.WaitCover && !strings.HasPrefix(strings.TrimSpace(m.Text), "/") && !forwardedBook(m) {
		text, rows, e = c.receiveCover(m)
	} else if d := m.Document; d != nil {
		doc := *d
		doc.Name = tidyBookName(doc.Name)
		text, rows, e = c.document(doc)
	} else if len(m.Photo) > 0 && p.Text != "" {
		return nil
	} else {
		cmd := strings.TrimSpace(m.Text)
		// Also accept Telegram deep links and /start@bot in private chats.
		if words := strings.Fields(cmd); len(words) > 0 {
			name, _, _ := strings.Cut(words[0], "@")
			if name == "/start" {
				return c.reopenPanel()
			}
		}
		text, rows, e = c.command(cmd)
	}
	if e != nil {
		c.p.Gallery, c.p.Z = nil, nil
		text = e.Error()
		rows = Rows{queueButton, home}
	}
	return c.present(text, rows)
}
func (c *chat) document(d Doc) (string, Rows, error) {
	if _, e := cleanName(d.Name); e != nil {
		return "", nil, e
	}
	if d.Size == 0 {
		var info Doc
		if e := c.api.call(c.ctx, "getFile", Params{"file_id": d.ID}, &info); e != nil {
			return "", nil, e
		}
		d.Size = info.Size
	}
	if c.cfg.Local == "" && d.Size > 20*mib {
		return "", nil, errors.New("Лимит облачного Telegram — 20 МБ. В LuCI включите «Большие файлы в Telegram» или загрузите книгу через LuCI.")
	}
	if d.Size > c.cfg.Max*mib {
		return "", nil, fmt.Errorf("Файл больше допустимых %d МиБ. Проверьте лимит исходника в LuCI.", c.cfg.Max)
	}
	if d.Size > 20*mib {
		_ = c.present("Загружаю файл на NanoPi…", Rows{queueButton})
	}
	if c.cfg.family() {
		if !c.allowed(c.ctx, c.uid) {
			return "", nil, errGroup
		}
		release, e := c.acquire(c.ctx)
		if e != nil {
			return "", nil, e
		}
		defer release()
	}
	return c.accept(d.Name, d.Size, func(w io.Writer) error { return c.api.download(c.ctx, d, w) })
}

func (b *Bot) result(ctx context.Context, j Job, state, msg string) error {
	defer b.lockPanel(j.UID)()
	p, e := b.prefs(j.UID)
	if e != nil {
		return e
	}
	c := &chat{Bot: b, ctx: ctx, uid: j.UID, p: p}
	if p.Watch != j.ID && p.Text != "" {
		// Keep the active menu intact. A single status line replaces older notices.
		notice := fmt.Sprintf("#%d · %s · %s", j.ID, statuses[state], j.Output)
		base, _, _ := strings.Cut(p.Text, "\n\nПоследнее задание\n")
		rows := p.Rows
		if !slices.ContainsFunc(rows, func(row []Button) bool {
			return slices.ContainsFunc(row, func(b Button) bool { return strings.HasPrefix(b.Data, "queue:") })
		}) {
			rows = append(rows, queueButton)
		}
		return c.present(base+"\n\nПоследнее задание\n"+notice, rows)
	}
	c.p.Watch = 0
	rows := Rows{}
	if state == "failed" {
		rows.add("Повторить отправку", "retry:"+strconv.FormatInt(j.ID, 10))
	}
	rows = append(rows, queueButton, home)
	return c.present(fmt.Sprintf("#%d · %s\n%s\n%s\n\n%s\n\nМожно прикрепить следующий файл.", j.ID, statuses[state], j.Output, j.Dest.Label, msg), rows)
}
