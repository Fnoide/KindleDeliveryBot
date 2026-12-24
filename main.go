package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

func (c *chat) stats() string {
	var pending, busy, failed int
	err := c.QueryRow("SELECT count(*) FILTER(WHERE state='pending'),count(*) FILTER(WHERE state='busy'),count(*) FILTER(WHERE state='failed') FROM jobs WHERE uid=?", c.uid).Scan(&pending, &busy, &failed)
	if err != nil {
		return "Очередь временно недоступна"
	}
	return fmt.Sprintf("NanoPi · %s\n%s\nСвободно на диске — %d МиБ\nВ очереди %d · в работе %d · ошибок %d\nЛимит обработчиков — %d", runtime.GOARCH, systemStats(), freeSpace(c.cfg.Root)/mib, pending, busy, failed, c.cfg.Workers)
}
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (b *Bot) process(ctx context.Context, j Job) error {
	if !b.validJob(ctx, j) {
		return b.finish(j, "failed", "Пользователь или Kindle отключён. Откройте /start", 0)
	}
	state, msg := "accepted", "Amazon обработает книгу. Синхронизируйте библиотеку Kindle."
	unlock, err := b.conversionLock(ctx)
	if err != nil {
		return b.finish(j, "failed", "Обработка прервана. Повторите из очереди.", 0)
	}
	if b.cfg.family() && !enoughMemory(192) {
		unlock()
		return b.finish(j, "pending", "Ожидание свободной памяти", 30)
	}
	file, err := b.cfg.convert(ctx, j, b.folder(j.ID))
	unlock()
	if err != nil {
		state = "failed"
		msg = "Ошибка конвертации. Проверьте формат, отсутствие DRM и свободное место."
		if strings.Contains(err.Error(), "нужен Calibre") || err == errPages || err == errResolution || err == errSymbols || err == errLayout || err == errPDF || err == errPDFMemory || err == errCoverBook || err == errCoverFile || err == errCoverRequired {
			msg = err.Error()
		}
	} else if b.cfg.family() && !b.validJob(ctx, j) {
		return b.finish(j, "failed", "Не удалось подтвердить доступ перед отправкой.", 0)
	} else if err = b.cfg.deliver(ctx, j, file); err != nil {
		state = "failed"
		msg = err.Error()
	}
	if err = b.finish(j, state, msg, 0); err != nil {
		return err
	}
	if b.cfg.family() && !b.allowed(ctx, j.UID) {
		return nil
	}
	return b.result(ctx, j, state, msg)
}
func (b *Bot) worker(ctx context.Context) {
	// Linux nice applies per thread. Keep this worker and its children on a
	// lower-priority thread without lowering the polling loop priority.
	runtime.LockOSThread()
	if e := priority(b.cfg.Nice); e != nil {
		log.Printf("nice: %v", e)
	}
	for ctx.Err() == nil {
		j, e := b.claim()
		if e == sql.ErrNoRows {
			pause(ctx, 2*time.Second)
			continue
		}
		if e != nil {
			log.Printf("claim: %v", e)
			pause(ctx, 5*time.Second)
			continue
		}
		if e = b.process(ctx, j); e != nil {
			log.Printf("finish #%d: %v", j.ID, e)
		}
	}
}
func (b *Bot) run(parent context.Context) error {
	if e := b.recover(); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait(); b.tasks.Wait() }()
	for range b.cfg.Workers {
		wg.Go(func() { b.worker(ctx) })
	}
	var offset int64
	if e := b.QueryRow("SELECT coalesce((SELECT value FROM cursor WHERE id=1),0)").Scan(&offset); e != nil {
		return e
	}
	log.Printf("KindleDeliveryBot started (%d workers)", b.cfg.Workers)
	for ctx.Err() == nil {
		var updates []Update
		e := b.api.call(ctx, "getUpdates", Params{"offset": offset, "timeout": 30, "limit": 10, "allowed_updates": []string{"message", "callback_query"}}, &updates)
		if e != nil {
			log.Print(e)
			pause(ctx, 6*time.Second)
			continue
		}
		for _, u := range updates {
			if e = b.handle(ctx, u); e != nil {
				log.Printf("update %d: %v", u.ID, e)
			}
			if ctx.Err() != nil {
				return nil
			}
			offset = u.ID + 1
			if _, e = b.Exec("INSERT OR REPLACE INTO cursor VALUES(1,?)", offset); e != nil {
				return e
			}
		}
	}
	return nil
}
func start() error {
	path := flag.String("config", "/etc/kindlebot/config.json", "JSON configuration")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch flag.Arg(0) {
	case "local-serve":
		return startLocalServer()
	case "local-job":
		return runLocalJob(ctx, *path)
	}
	if flag.Arg(0) == "rpc" {
		return serveRPC(ctx, *path, flag.Arg(1), flag.Arg(2), os.Stdin, os.Stdout)
	}
	if flag.Arg(0) == "ids" {
		data, e := os.ReadFile(*path)
		if e != nil {
			return e
		}
		var bootstrap Config
		if e = json.Unmarshal(data, &bootstrap); e != nil {
			return e
		}
		var updates []Update
		if e = telegram(bootstrap).call(ctx, "getUpdates", Params{"timeout": 2}, &updates); e != nil {
			return e
		}
		for _, u := range updates {
			if u.Message.Chat.Type == "private" && u.Message.Text == "/id" {
				fmt.Println("Telegram ID", u.Message.From.ID)
			}
		}
		return nil
	}
	c, e := readConfig(*path, flag.Arg(0) == "test-converter" || flag.Arg(0) == "logout-cloud")
	if e != nil {
		return e
	}
	api := telegram(c)
	switch flag.Arg(0) {
	case "logout-cloud":
		if c.Local != "" {
			return errors.New("сначала отключите local_api_dir")
		}
		return api.call(ctx, "logOut", Params{}, nil)
	case "test-converter":
		return testConverter(ctx, c)
	case "check", "run", "":
	default:
		return errors.New("команды: run, check, ids, test-converter, logout-cloud")
	}
	store, e := openStore(c)
	if e != nil {
		return e
	}
	defer store.Close()
	if flag.Arg(0) == "check" {
		var me struct{ Username string }
		if e = api.call(ctx, "getMe", Params{}, &me); e != nil {
			return e
		}
		var hook struct{ URL string }
		if e = api.call(ctx, "getWebhookInfo", Params{}, &hook); e != nil {
			return e
		}
		if hook.URL != "" {
			return errors.New("для бота включён webhook")
		}
		fmt.Println("Telegram @" + me.Username + " · SQLite OK")
		for _, name := range []string{"fbc", "boko", "go-comic-converter"} {
			p := c.tool(name)
			if _, e = os.Stat(p); e != nil {
				fmt.Println("Отсутствует", filepath.Base(p))
			}
		}
		return nil
	}
	return (&Bot{store, api}).run(ctx)
}
func main() {
	if e := start(); e != nil {
		log.Fatal(e)
	}
}
