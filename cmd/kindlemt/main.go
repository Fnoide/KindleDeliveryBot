// kindlemt runs for one operation. Session data, app credentials and QR codes
// never appear in process arguments, logs, the bot database or chat messages.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"rsc.io/qr"
)

type task struct {
	mtwire.Request
	status   mtwire.Status
	pair     mtwire.Pair
	streamed bool
}
type hint string

func (h hint) Error() string { return string(h) }
func safe(e error) string {
	var h hint
	switch {
	case e == nil:
		return ""
	case errors.As(e, &h):
		return string(h)
	case tgerr.Is(e, "SESSION_REVOKED", "AUTH_KEY_UNREGISTERED", "SESSION_EXPIRED", "USER_DEACTIVATED"):
		return "Сессия Telegram недействительна. Проверьте подключение в LuCI."
	case tgerr.Is(e, "PASSWORD_HASH_INVALID"):
		return "Неверный облачный пароль. Начните привязку заново."
	case tgerr.Is(e, "API_ID_INVALID"):
		return "Проверьте api_id и api_hash приложения Telegram."
	case tgerr.Is(e, "FLOOD_WAIT", "FLOOD_PREMIUM_WAIT"):
		return "Telegram ограничил частоту запросов. Повторите позже."
	default:
		return "Нет подтверждения от Telegram. Проверьте соединение и сессию в LuCI."
	}
}
func (t *task) report(msg, qrImage string, password, busy bool) error {
	t.status = mtwire.Status{Ticket: t.Ticket, Message: msg, QR: qrImage, Password: password, Busy: busy, Expires: time.Now().Add(4 * time.Minute).Unix()}
	return mtwire.Save(filepath.Join(t.Dir, "status.json"), t.status)
}
func (t *task) password(ctx context.Context) (string, error) {
	path := filepath.Join(t.Dir, "two-step.sock")
	os.Remove(path)
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return "", e
	}
	defer listener.Close()
	if e = t.report("Введите облачный пароль Telegram в LuCI.", "", true, true); e != nil {
		return "", e
	}
	end, _ := ctx.Deadline()
	if end.IsZero() {
		end = time.Now().Add(time.Minute)
	}
	listener.SetDeadline(end)
	c, e := listener.AcceptUnix()
	if e != nil {
		return "", e
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var data struct{ Ticket, Password string }
	if e = json.NewDecoder(io.LimitReader(c, 2048)).Decode(&data); e != nil || data.Ticket != t.Ticket || data.Password == "" {
		return "", hint("Не удалось подтвердить вход.")
	}
	_ = t.report("Telegram проверяет вход…", "", false, true)
	return data.Password, nil
}
func (t *task) login(ctx context.Context, api *tg.Client, migrate func(context.Context, int) error, loggedIn qrlogin.LoggedIn) error {
	q := qrlogin.NewQR(api, t.AppID, t.Hash, qrlogin.Options{Migrate: migrate, Password: t.password})
	_, e := q.Auth(ctx, loggedIn, func(ctx context.Context, tok qrlogin.Token) error {
		im, err := tok.Image(qr.M)
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		if err = png.Encode(&buf, im); err != nil {
			return err
		}
		return t.report("Подтвердите вход в Telegram на телефоне.", base64.StdEncoding.EncodeToString(buf.Bytes()), false, true)
	})
	return e
}
func (t *task) execute(ctx context.Context) error {
	login := t.Action == "login"
	t.pair = mtwire.Read[mtwire.Pair](t.Dir, "pair.json")
	if login {
		if t.pair.Key != "" {
			return hint("Сначала отключите прежнюю сессию.")
		}
		t.pair = mtwire.Pair{Owner: t.Owner, Key: rand.Text(), Bot: t.Bot, AppID: t.AppID, Hash: t.Hash, Binding: t.Binding}
	} else if t.pair.Key == "" || t.Owner != t.pair.Owner || t.Owner <= 0 {
		return hint("Владелец должен подключить Telegram в LuCI.")
	}
	if t.Action != "logout" && (t.Binding == "" || t.pair.Binding != t.Binding || t.Ticket == "" && t.Peer != t.pair.Peer) {
		return hint("Группа или подключение изменились. Проверьте сессию в LuCI.")
	}
	key := filepath.Join(t.Dir, t.pair.Key+".session")
	if login {
		defer func() {
			if mtwire.Read[mtwire.Pair](t.Dir, "pair.json").Key != t.pair.Key {
				os.Remove(key)
			}
		}()
	}
	opt := telegram.Options{SessionStorage: &session.FileStorage{Path: key}, Device: telegram.DeviceConfig{DeviceModel: "NanoPi R3S", SystemVersion: "OpenWrt", AppVersion: "KindleDeliveryBot 3.6.1"}}
	var loggedIn qrlogin.LoggedIn
	if login {
		dispatcher := tg.NewUpdateDispatcher()
		loggedIn = qrlogin.OnLoginToken(dispatcher)
		opt.UpdateHandler = dispatcher
	}
	c := telegram.NewClient(t.pair.AppID, t.pair.Hash, opt)
	return c.Run(ctx, func(ctx context.Context) error {
		if login {
			if err := t.login(ctx, c.API(), c.MigrateTo, loggedIn); err != nil {
				return err
			}
			defer func() {
				if mtwire.Read[mtwire.Pair](t.Dir, "pair.json").Key != t.pair.Key {
					_, _ = c.API().AuthLogOut(ctx)
				}
			}()
		}
		if t.Action == "logout" {
			_, e := c.API().AuthLogOut(ctx)
			if e != nil && !tgerr.Is(e, "AUTH_KEY_UNREGISTERED", "SESSION_REVOKED", "SESSION_EXPIRED") {
				return e
			}
			return nil
		}
		self, e := c.Self(ctx)
		if e != nil {
			return e
		}
		if self.ID != t.Owner || self.Bot {
			return hint("Вход отменён. Нужен Telegram-аккаунт владельца из LuCI.")
		}
		r, e := c.API().ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: t.pair.Bot})
		if e != nil {
			return hint("Не удалось найти персонального бота. Проверьте @имя.")
		}
		target, ok := r.Peer.(*tg.PeerUser)
		if !ok {
			return hint("Ожидался Telegram-бот.")
		}
		for _, u := range r.Users {
			b, ok := u.(*tg.User)
			if !ok || b.ID != target.UserID || !b.Bot || b.AccessHash == 0 {
				continue
			}
			if login {
				if strings.HasSuffix(t.Binding, ":"+strconv.FormatInt(b.ID, 10)) {
					return hint("Нужен персональный бот Z-Library. Вы выбрали KindleDeliveryBot.")
				}
				t.pair.Peer = b.ID
				return mtwire.Save(filepath.Join(t.Dir, "pair.json"), t.pair)
			}
			if b.ID != t.pair.Peer {
				return hint("У бота сменился Telegram ID. Подключение остановлено.")
			}
			if t.Action == "check" {
				return nil
			}
			return t.library(ctx, c, &tg.InputPeerUser{UserID: b.ID, AccessHash: b.AccessHash})
		}
		return hint("Проверьте имя персонального бота.")
	})
}
func main() {
	var t task
	if json.NewDecoder(io.LimitReader(os.Stdin, 8192)).Decode(&t.Request) != nil || t.Dir == "" || t.Owner <= 0 {
		os.Exit(1)
	}
	admin := t.Ticket != ""
	timeout := 50 * time.Second
	if t.Action == "login" {
		timeout = 3 * time.Minute
	}
	if t.Action == "book" {
		timeout = 12 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	lockCtx, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	unlock, e := mtwire.Lock(lockCtx, t.Dir)
	if e != nil {
		e = hint("NanoPi занят. Повторите после завершения операции.")
	} else {
		defer unlock()
		e = t.execute(ctx)
	}
	if admin {
		msg := "Сессия активна. Персональный бот найден."
		if t.Action == "logout" && e == nil {
			if err := os.Remove(filepath.Join(t.Dir, "pair.json")); err != nil {
				msg = "Сессия отозвана. Проверьте локальные файлы MTProto."
			} else {
				os.Remove(filepath.Join(t.Dir, t.pair.Key+".session"))
				msg = "Сессия отключена."
			}
		}
		if e != nil {
			msg = safe(e)
		}
		_ = t.report(msg, "", false, false)
		return
	}
	if e != nil {
		if !t.streamed {
			_ = json.NewEncoder(os.Stdout).Encode(mtwire.Response{Error: safe(e)})
		}
		os.Exit(1)
	}
}
