package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

type FamilyConfig struct {
	Group   int64  `json:"group"`
	Target  string `json:"target"`
	Search  bool   `json:"search"`
	Inbox   bool   `json:"inbox"`
	History bool   `json:"history"`
	Queries bool   `json:"queries"`
	Daily   int    `json:"daily"`
}

func (c Config) family() bool         { return c.Family.Group < 0 }
func (c Config) owner(uid int64) bool { return len(c.Users) > 0 && uid == c.Users[0] }
func (c Config) canTarget(uid int64, key string) bool {
	return !c.family() || c.owner(uid) || key == c.Family.Target
}
func (c Config) mtBinding() string {
	return strconv.FormatInt(c.Family.Group, 10) + ":" + strings.Split(c.Token, ":")[0]
}
func (c Config) scope() string {
	if !c.family() {
		return ""
	}
	return fmt.Sprintf("%d:%d:%s:%s", c.Family.Group, c.Users[0], strings.Split(c.Token, ":")[0], c.Family.Target)
}
func (c Config) mtDir() string { return filepath.Join(filepath.Dir(c.accountDir), "mtproto") }
func (c *Config) validateFamily() error {
	f := &c.Family
	if f.Group > 0 || f.Group < -4503599627370495 || f.Daily < 0 || f.Daily > 1000 {
		return errors.New("Проверьте ID группы и лимит скачиваний")
	}
	if !c.family() {
		return nil
	}
	if f.Target == "" && len(c.Targets) == 1 {
		for k := range c.Targets {
			f.Target = k
		}
	}
	if _, ok := c.Targets[f.Target]; !ok {
		return errors.New("Выберите семейный Kindle")
	}
	c.Workers = 1
	return nil
}

var errGroup = errors.New("Доступ только для участников выбранной группы. Если вы уже в группе, проверьте права бота и повторите позже.")

func (t *Telegram) member(ctx context.Context, group, uid int64, admin bool) bool {
	var m struct {
		Status string
		User   struct {
			ID  int64
			Bot bool `json:"is_bot"`
		}
		Member bool `json:"is_member"`
	}
	if group >= 0 || uid <= 0 || t.call(ctx, "getChatMember", Params{"chat_id": group, "user_id": uid}, &m) != nil || m.User.ID != uid {
		return false
	}
	if admin {
		return m.Status == "administrator" || m.Status == "creator"
	}
	return !m.User.Bot && (m.Status == "member" || m.Status == "administrator" || m.Status == "creator" || m.Status == "restricted" && m.Member)
}
func (b *Bot) allowed(parent context.Context, uid int64) bool {
	if !b.cfg.family() {
		return slices.Contains(b.cfg.Users, uid)
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	id, _ := strconv.ParseInt(strings.Split(b.cfg.Token, ":")[0], 10, 64)
	return b.api.member(ctx, b.cfg.Family.Group, id, true) && b.api.member(ctx, b.cfg.Family.Group, uid, false)
}
func (b *Bot) validJob(ctx context.Context, j Job) bool {
	if !b.cfg.enabled(j.Dest) || !b.cfg.canTarget(j.UID, targetID(j.Dest.Account, j.Dest.Serial)) {
		return false
	}
	var scope string
	if b.QueryRow("SELECT coalesce((SELECT scope FROM family_jobs WHERE job_id=?),'')", j.ID).Scan(&scope) != nil || scope != b.cfg.scope() {
		return false
	}
	return b.allowed(ctx, j.UID)
}
func (c Config) groupInfo(ctx context.Context, group int64) (Params, error) {
	if group >= 0 || len(c.Users) == 0 {
		return nil, errors.New("Добавьте владельца и укажите отрицательный ID группы")
	}
	t := telegram(c)
	var info struct {
		ID          int64
		Title, Type string
	}
	id, _ := strconv.ParseInt(strings.Split(c.Token, ":")[0], 10, 64)
	if t.call(ctx, "getChat", Params{"chat_id": group}, &info) != nil || info.ID != group || !in(info.Type, "group supergroup") {
		return nil, errors.New("Группа не найдена. Добавьте бота и отправьте /group в группе")
	}
	if !t.member(ctx, group, id, true) {
		return nil, errors.New("Назначьте KindleDeliveryBot администратором этой группы")
	}
	if !t.member(ctx, group, c.Users[0], false) {
		return nil, errors.New("Владелец должен состоять в группе")
	}
	return Params{"title": fieldText(info.Title, 120)}, nil
}
func (c *chat) familyMenu(limit int64, r Rows) (string, Rows, error) {
	f := c.cfg.Family
	if f.Search {
		r.add("🔎 Найти книгу", "library")
		if f.Queries {
			r.add("🕐 История поиска", "queries:0")
		}
		r.add("⭐ Избранные книги", "stars:0")
	}
	if f.History {
		r.add("📖 История отправок", "history:0")
	}
	if f.Inbox || c.cfg.owner(c.uid) {
		r.add("📂 Файлы NanoPi", "inbox:0")
	}
	r = append(r, []Button{{"📋 Моя очередь", "queue:0"}, {"Помощь", "help"}})
	if c.cfg.owner(c.uid) {
		r.add("📊 NanoPi", "stats")
	}
	message := "Отправить на Kindle · " + c.cfg.Targets[f.Target].Label + "\n\nПрикрепите файл как документ."
	if f.Search {
		message += " Или найдите книгу через общий аккаунт. Лимит Z-Library общий."
	}
	if f.History || f.Queries {
		message += "\nУчастникам группы доступна общая история."
	}
	return message + fmt.Sprintf("\n\nЧерез Telegram до %d МиБ · в Amazon до 200 МБ.", limit), r, nil
}
func (s *Store) acquire(ctx context.Context) (func(), error) {
	select {
	case s.heavy <- struct{}{}:
		return func() { <-s.heavy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *Store) conversionLock(ctx context.Context) (func(), error) {
	if !s.cfg.family() {
		return func() {}, nil
	}
	release, e := s.acquire(ctx)
	if e != nil {
		return nil, e
	}
	unlock, e := mtwire.Lock(ctx, s.cfg.mtDir())
	if e != nil {
		release()
		return nil, e
	}
	return func() { unlock(); release() }, nil
}
func enoughMemory(minMiB int64) bool { n := availableMemory(); return n < 0 || n >= minMiB*mib }
