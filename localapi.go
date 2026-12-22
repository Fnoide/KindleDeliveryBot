package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	managedCache  = "/opt/kindlebot-telegram"
	localInit     = "/etc/init.d/kindlebot-api"
	localSecrets  = "/etc/kindlebot/telegram.json"
	localLock     = "/etc/kindlebot/.telegram-lock"
	localProgress = "/etc/kindlebot/telegram-status.json"
	localLogout   = "/etc/kindlebot/.cloud-logout"
	localURL      = "127.0.0.1:8081"
)

type apiLogin struct {
	ID   string `json:"api_id"`
	Hash string `json:"api_hash"`
}

func (a apiLogin) valid() bool {
	id, e := strconv.ParseInt(a.ID, 10, 32)
	return e == nil && id > 0 && strconv.FormatInt(id, 10) == a.ID && regexp.MustCompile("^[0-9a-fA-F]{32}$").MatchString(a.Hash)
}

type localRequest struct {
	Action   string   `json:"action"`
	Login    apiLogin `json:"login"`
	Revision string   `json:"revision"`
}

func privateFile(path string, value any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".staging-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(value)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func savedLogin() (a apiLogin) {
	data, _ := os.ReadFile(localSecrets)
	_ = json.Unmarshal(data, &a)
	return
}

func startLocalServer() error {
	a := savedLogin()
	if !a.valid() {
		return errors.New("проверьте параметры локального Telegram API")
	}
	// exec replaces the launcher, so procd supervises the real server. Never pass
	// the API hash on the command line, in procd metadata or in a shell script.
	return runServer([]string{"/opt/kindlebot/bin/telegram-bot-api", "--local", "--http-ip-address=127.0.0.1", "--http-port=8081", "--username=nobody", "--dir=" + managedCache, "--temp-dir=" + managedCache}, []string{"PATH=/usr/bin:/bin", "TELEGRAM_API_ID=" + a.ID, "TELEGRAM_API_HASH=" + a.Hash})
}

func localBusy() bool {
	st, e := os.Stat(localLock)
	return e == nil && time.Since(st.ModTime()) < 15*time.Minute
}
func apiListening() bool {
	c, e := net.DialTimeout("tcp", localURL, 400*time.Millisecond)
	if e != nil {
		return false
	}
	c.Close()
	return true
}
func localStatus(ctx context.Context, file string) Params {
	data, _ := os.ReadFile(file)
	c, _ := parseConfig(data)
	var msg string
	b, _ := os.ReadFile(localProgress)
	_ = json.Unmarshal(b, &msg)
	return Params{"busy": localBusy(), "message": msg, "managed": c.Local == managedCache, "manual": c.Local != "" && c.Local != managedCache, "saved": savedLogin().valid(), "running": exec.CommandContext(ctx, localInit, "running").Run() == nil && apiListening()}
}

func requestLocal(file, action string, p setupRequest) (Params, error) {
	if action != "local-install" && action != "local-cloud" {
		return nil, errors.New("неизвестное действие")
	}
	if p.Login.ID == "" && p.Login.Hash == "" {
		p.Login = savedLogin()
	}
	if action == "local-install" && !p.Login.valid() {
		return nil, errors.New("Нужны числовой api_id и api_hash из 32 шестнадцатеричных символов с my.telegram.org")
	}
	b, e := os.ReadFile(file)
	if e != nil || revision(b) != p.Revision {
		return nil, errors.New("Настройки изменились. Обновите страницу")
	}
	c, e := loadConfig(file)
	if e != nil {
		return nil, e
	}
	if c.Local != "" && c.Local != managedCache {
		return nil, errors.New("Настроен сторонний Bot API. Сначала остановите его и отключите ручной режим")
	}
	if action == "local-install" && c.Max*mib < amazonLimit {
		return nil, errors.New("Увеличьте лимит исходника хотя бы до 191 МиБ")
	}
	if c.Local == "" && action == "local-cloud" {
		return nil, errors.New("Уже используется облачный API")
	}
	if localBusy() {
		return nil, errors.New("Уже выполняется переключение")
	}
	if st, e := os.Stat(localLock); e == nil && time.Since(st.ModTime()) >= 15*time.Minute {
		os.Remove(localLock)
	}
	lock, e := os.OpenFile(localLock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return nil, errors.New("Не удалось начать установку")
	}
	lock.Close()
	_ = privateFile(localProgress, "Проверка настроек…")
	request, _ := json.Marshal(localRequest{action, p.Login, p.Revision})
	// A detached worker outlives the short rpcd request. No secret in argv.
	cmd := exec.Command("/opt/kindlebot/bin/kindlebot", "-config", file, "local-job")
	input, writer, e := os.Pipe()
	if e != nil {
		os.Remove(localLock)
		return nil, e
	}
	defer input.Close()
	_, e = writer.Write(request)
	writer.Close()
	if e != nil {
		os.Remove(localLock)
		return nil, e
	}
	cmd.Stdin = input
	if e = cmd.Start(); e != nil {
		os.Remove(localLock)
		return nil, errors.New("Не удалось запустить установщик")
	}
	_ = cmd.Process.Release()
	return Params{"success": true}, nil
}

func runLocalJob(parent context.Context, file string) error {
	defer os.Remove(localLock)
	ctx, cancel := context.WithTimeout(parent, 12*time.Minute)
	defer cancel()
	var req localRequest
	if json.NewDecoder(io.LimitReader(os.Stdin, 2048)).Decode(&req) != nil {
		return privateFile(localProgress, "Не удалось получить параметры установки")
	}
	msg := switchAPI(ctx, file, req)
	return privateFile(localProgress, msg)
}

type localServices struct {
	run       func(string, string) bool
	install   func() error
	listening func() bool
	telegram  func(Config) *Telegram
}

func switchAPI(ctx context.Context, file string, req localRequest) string {
	services := localServices{
		run: func(init, action string) bool { return exec.CommandContext(ctx, init, action).Run() == nil },
		install: func() error {
			if freeSpace("/opt") < 640*mib {
				return errors.New("Освободите не менее 640 МиБ в /opt для сервера и кэша")
			}
			if exec.CommandContext(ctx, "/opt/kindlebot/bin/telegram-install.sh").Run() != nil {
				return errors.New("Ошибка установки. Проверьте доступ к GitHub, права /opt, curl и наличие пользователя nobody")
			}
			return nil
		},
		listening: apiListening,
		telegram:  telegram,
	}
	return services.migrate(ctx, file, req)
}

func (services localServices) migrate(ctx context.Context, file string, req localRequest) string {
	c, e := loadConfig(file)
	if e != nil {
		return "Проверьте сохранённые настройки Telegram и Amazon"
	}
	unchanged := func() bool { b, e := os.ReadFile(file); return e == nil && revision(b) == req.Revision }
	if !unchanged() {
		return "Настройки изменены. Повторите операцию"
	}
	run := services.run
	dir := filepath.Dir(file)
	progress := filepath.Join(dir, filepath.Base(localProgress))
	logoutMarker := filepath.Join(dir, filepath.Base(localLogout))
	credentials := filepath.Join(dir, filepath.Base(localSecrets))
	step := func(note string) { _ = privateFile(progress, note) }
	install := req.Action == "local-install"
	if install {
		if !req.Login.valid() {
			return "Проверьте api_id и api_hash"
		}
		if services.listening() && !run(localInit, "running") {
			return "Порт 8081 занят другим процессом. Настройки не изменены"
		}
		step("Установка сервера Telegram и проверка SHA-256…")
		if e := services.install(); e != nil {
			return e.Error()
		}
	} else if req.Action != "local-cloud" || c.Local != managedCache {
		return "Локальный сервер не настроен"
	}
	if !unchanged() {
		return "Настройки изменены. Повторите операцию"
	}
	// An interrupted cloud logout can be retried locally without a second logout.
	var tokenID string
	mark, _ := os.ReadFile(logoutMarker)
	_ = json.Unmarshal(mark, &tokenID)
	loggedOut := tokenID == revision([]byte(c.Token))
	if !install && loggedOut {
		if st, e := os.Stat(logoutMarker); e == nil && time.Since(st.ModTime()) < 10*time.Minute {
			return "Telegram разрешит возврат через 10 минут после выхода из облака. Повторите позже"
		}
	}
	wasRunning := run(initPath, "running")
	if wasRunning {
		s, err := openStore(c)
		if err != nil {
			return "Не удалось проверить очередь"
		}
		var n int
		err = s.QueryRow("SELECT count(*) FROM jobs WHERE state='busy'").Scan(&n)
		s.Close()
		if err != nil || n != 0 {
			return "Дождитесь окончания отправок и повторите"
		}
		if !run(initPath, "stop") {
			return "Не удалось остановить бота"
		}
	}
	resume := wasRunning
	defer func() {
		if resume {
			run(initPath, "start")
		}
	}()
	if install {
		step("Запуск на 127.0.0.1:8081…")
		if privateFile(credentials, req.Login) != nil {
			return "Не удалось сохранить данные Telegram"
		}
		if !run(localInit, "restart") {
			return "Не удалось запустить службу kindlebot-api"
		}
		for i := 0; i < 30 && !services.listening(); i++ {
			if !pause(ctx, 500*time.Millisecond) {
				return "Превышено время запуска"
			}
		}
		if !run(localInit, "running") || !services.listening() {
			return "Локальный сервер не запустился. Проверьте порт 8081 и каталог /opt/kindlebot-telegram"
		}
		if !run(localInit, "enable") {
			return "Не удалось включить автозапуск Bot API"
		}
		if c.Local == "" && !loggedOut {
			step("Проверка токена и выход из облачного Bot API…")
			api := services.telegram(c)
			if api.call(ctx, "getMe", Params{}, nil) != nil {
				return "Проверьте токен и доступ к api.telegram.org. Переключение не выполнено"
			}
			var ok bool
			if api.call(ctx, "logOut", Params{}, &ok) != nil || !ok {
				return "Telegram не подтвердил выход из облака. Проверьте соединение и повторите"
			}
			resume = false
			if privateFile(logoutMarker, revision([]byte(c.Token))) != nil {
				return "Облако отключено. Проверьте свободное место и повторите вход через 10 минут"
			}
		}
		c.Local = managedCache
	} else {
		step("Выход из локального Bot API…")
		var ok bool
		if !run(localInit, "running") || services.telegram(c).call(ctx, "logOut", Params{}, &ok) != nil || !ok {
			return "Локальный сервер не подтвердил выход. Проверьте его состояние и повторите"
		}
		resume = false
		if !run(localInit, "disable") || !run(localInit, "stop") {
			return "Не удалось остановить локальный сервер"
		}
		os.Remove(logoutMarker)
		c.Local = ""
	}
	if !unchanged() || privateFile(file, c) != nil {
		return "Не удалось записать режим. Обновите страницу и повторите"
	}
	resume = false
	step("Проверка доступа Telegram через getMe…")
	api := services.telegram(c)
	for i := 0; i < 6; i++ {
		var me struct{ ID int64 }
		token, _, _ := strings.Cut(c.Token, ":")
		if api.call(ctx, "getMe", Params{}, &me) == nil && strconv.FormatInt(me.ID, 10) == token {
			if !run(initPath, "start") {
				return "Telegram подключён. Запустите бота в разделе «Управление службой»"
			}
			if install {
				return "Локальный Bot API подключён. Проверка getMe пройдена. Отправьте книгу документом"
			}
			return "Бот вернулся в облачный API. Лимит загрузки через Telegram — 20 МБ"
		}
		if !pause(ctx, 3*time.Second) {
			break
		}
	}
	return "Telegram не подтвердил вход. Бот остановлен. Проверьте api_id, api_hash и сеть, затем повторите настройку"
}
