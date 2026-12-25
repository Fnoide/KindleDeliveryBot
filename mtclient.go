package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

const mtPath = "/opt/kindlebot/bin/kindlemt"

type receiveRemote func(name string, size int64, stream io.Reader) error
type remoteFn func(context.Context, mtwire.Request, receiveRemote) (mtwire.Response, error)

func mtCommand(ctx context.Context) *exec.Cmd {
	var cmd *exec.Cmd
	if ctx == nil {
		cmd = exec.Command(mtPath)
	} else {
		cmd = exec.CommandContext(ctx, mtPath)
	}
	cmd.Env = []string{"GOMEMLIMIT=64MiB", "GOMAXPROCS=1", "PATH=/usr/bin:/bin"}
	return cmd
}
func runRemote(parent context.Context, req mtwire.Request, receive receiveRemote) (mtwire.Response, error) {
	var result mtwire.Response
	problem := errors.New("Не удалось получить ответ от MTProto. Проверьте сессию в LuCI.")
	if !enoughMemory(128) {
		return result, errors.New("Недостаточно свободной памяти для MTProto. Повторите позже.")
	}
	ctx, cancel := context.WithTimeout(parent, 13*time.Minute)
	defer cancel()
	cmd := mtCommand(ctx)
	data, e := json.Marshal(req)
	if e != nil {
		return result, problem
	}
	cmd.Stdin = bytes.NewReader(data)
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return result, problem
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			pipe.Close()
			_ = cmd.Wait()
		}
	}()
	r := bufio.NewReaderSize(pipe, 64<<10)
	line, e := r.ReadSlice('\n')
	if e != nil || json.Unmarshal(line, &result) != nil {
		return result, problem
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	if req.Action == "book" {
		if result.Size <= 0 || result.Size > req.Limit || receive == nil {
			return result, problem
		}
		name, err := cleanName(tidyBookName(result.Name))
		if err != nil {
			return result, err
		}
		if err = receive(name, result.Size, r); err != nil {
			return result, err
		}
	}
	if e = cmd.Wait(); e != nil {
		return result, problem
	}
	return result, nil
}

// Use the local Bot API credentials only when both input fields are empty.
func mtAppLogin(login apiLogin, saved func() apiLogin) (apiLogin, error) {
	if login == (apiLogin{}) {
		login = saved()
		if !login.valid() {
			return apiLogin{}, errors.New("На NanoPi нет действительной пары ключей. Для QR-кода нужны api_id и api_hash с my.telegram.org/apps")
		}
	} else if !login.valid() {
		return apiLogin{}, errors.New("Проверьте оба поля приложения Telegram. Нужны числовой api_id и api_hash из 32 шестнадцатеричных символов")
	}
	return login, nil
}

func mtSetup(file, action string, p setupRequest) (Params, error) {
	data, e := os.ReadFile(file)
	if e != nil {
		return nil, e
	}
	c, e := parseConfig(data)
	if e != nil || len(c.Users) == 0 {
		return nil, errors.New("Укажите владельца в настройках Telegram")
	}
	dir := filepath.Join(filepath.Dir(file), "mtproto")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, errors.New("Нет доступа к каталогу MTProto")
	}
	pair := mtwire.Read[mtwire.Pair](dir, "pair.json")
	status := mtwire.Read[mtwire.Status](dir, "status.json")
	remaining := status.Expires - time.Now().Unix()
	if remaining <= 0 {
		status = mtwire.Status{}
	}
	active := pair.Key != ""
	same := p.ID != "" && p.ID == status.Ticket
	switch action {
	case "mt-status":
		reply := Params{"busy": status.Busy, "linked": active, "saved": savedLogin().valid(), "bot": pair.Bot, "message": status.Message}
		if active && (pair.Owner != c.Users[0] || pair.Binding != c.mtBinding()) {
			reply["message"] = "Владелец, бот или группа изменились. Отключите прежнюю сессию."
		}
		if status.Busy {
			reply["own"] = same
			reply["expires_in"] = min(remaining, 240)
		}
		if same && status.Busy {
			reply["qr"] = status.QR
			reply["password"] = status.Password
		}
		return reply, nil
	case "mt-forget":
		if status.Busy {
			return nil, errors.New("Дождитесь окончания операции")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		unlock, e := mtwire.Lock(ctx, dir)
		if e != nil {
			return nil, errors.New("Сессия используется. Повторите позднее.")
		}
		defer unlock()
		if !active || !accountID.MatchString(pair.Key) || pair.Key != mtwire.Read[mtwire.Pair](dir, "pair.json").Key {
			return nil, stale
		}
		if e = os.Remove(filepath.Join(dir, pair.Key+".session")); e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		if e = os.Remove(filepath.Join(dir, "pair.json")); e != nil {
			return nil, e
		}
		os.Remove(filepath.Join(dir, "status.json"))
		return Params{"success": true}, nil
	case "mt-password":
		if !same || !status.Password || p.Password == "" || len(p.Password) > 512 {
			return nil, errors.New("Запрос пароля истёк")
		}
		conn, err := net.DialTimeout("unix", filepath.Join(dir, "two-step.sock"), time.Second)
		if err != nil {
			return nil, errors.New("Время для подтверждения закончилось")
		}
		defer conn.Close()
		conn.SetWriteDeadline(time.Now().Add(time.Second))
		if json.NewEncoder(conn).Encode(Params{"Ticket": p.ID, "Password": p.Password}) != nil {
			return nil, errors.New("Повторите вход")
		}
		return Params{"success": true}, nil
	}
	if status.Busy {
		return nil, errors.New("Дождитесь окончания операции с MTProto")
	}
	if !enoughMemory(128) {
		return nil, errors.New("Для подключения освободите память на NanoPi")
	}
	request := mtwire.Request{Action: strings.TrimPrefix(action, "mt-"), Dir: dir, Ticket: rand.Text(), Owner: c.Users[0], Binding: c.mtBinding()}
	switch action {
	case "mt-login":
		if c.Users[0] <= 0 {
			return nil, errors.New("Укажите Telegram ID владельца первым и сохраните настройки")
		}
		if active || !c.family() || !c.Family.Search {
			return nil, errors.New("Сохраните семейный режим с поиском и отключите старую сессию")
		}
		request.Bot = zName(p.BotName)
		if request.Bot == "" {
			return nil, errors.New("Укажите @имя персонального бота Z-Library")
		}
		login, err := mtAppLogin(p.Login, savedLogin)
		if err != nil {
			return nil, err
		}
		request.AppID, _ = strconv.Atoi(login.ID)
		request.Hash = login.Hash
	case "mt-check", "mt-logout":
		if !active {
			return nil, errors.New("Нет подключённой сессии")
		}
		if action == "mt-logout" {
			request.Owner = pair.Owner
		}
	default:
		return nil, stale
	}
	// rpcd is short lived. Only the authenticated LuCI tab that started
	// pairing has the ticket to fetch its QR and submit a second factor.
	if err := mtwire.Save(filepath.Join(dir, "status.json"), mtwire.Status{Ticket: request.Ticket, Busy: true, Message: "Подключение к Telegram…", Expires: time.Now().Unix() + 240}); err != nil {
		return nil, err
	}
	cmd := mtCommand(nil)
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	err = json.NewEncoder(writer).Encode(request)
	writer.Close()
	cmd.Stdin = reader
	if err != nil || cmd.Start() != nil {
		os.Remove(filepath.Join(dir, "status.json"))
		return nil, errors.New("Не удалось запустить kindlemt. Обновите пакет для ARM64.")
	}
	_ = cmd.Process.Release()
	return Params{"ticket": request.Ticket}, nil
}
