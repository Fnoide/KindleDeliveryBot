package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Telegram struct {
	base, files, cache string
	client             *http.Client
}

func telegram(c Config) *Telegram {
	server := "https://api.telegram.org"
	if c.Local != "" {
		server = "http://127.0.0.1:8081"
	}
	return &Telegram{server + "/bot" + c.Token + "/", server + "/file/bot" + c.Token + "/", c.Local, &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type User struct {
	ID   int64
	Type string
}
type Doc struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
	Size int64  `json:"file_size"`
	Path string `json:"file_path"`
}
type Message struct {
	ID         int64 `json:"message_id"`
	From, Chat User
	Text       string
	Document   *Doc
	Origin     *struct {
		Type   string
		Sender struct {
			IsBot    bool `json:"is_bot"`
			Username string
		} `json:"sender_user"`
	} `json:"forward_origin"`
	Photo []struct {
		Doc
		Width, Height int64
	}
}
type Update struct {
	ID       int64 `json:"update_id"`
	Message  Message
	Callback *struct {
		ID, Data string
		From     User
		Message  Message
	} `json:"callback_query"`
}
type Button struct {
	Label string `json:"text"`
	Data  string `json:"callback_data"`
}
type Rows [][]Button
type Params map[string]any

var errPreview = errors.New("Telegram не смог показать обложку")
var errPanelMissing = errors.New("сообщение больше недоступно")

func (t *Telegram) call(ctx context.Context, method string, params Params, out any) error {
	timeout := 50 * time.Second
	if method == "getFile" && t.cache != "" {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, _ := json.Marshal(params)
	req, e := http.NewRequestWithContext(ctx, "POST", t.base+method, bytes.NewReader(body))
	if e != nil {
		return errors.New("неверный адрес Telegram")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := t.client.Do(req)
	if e != nil {
		return fmt.Errorf("Telegram %s недоступен", method)
	}
	defer resp.Body.Close()
	var reply struct {
		OK          bool
		Result      json.RawMessage
		Description string
	}
	e = json.NewDecoder(io.LimitReader(resp.Body, 8*mib)).Decode(&reply)
	if e == nil && !reply.OK && method == "editMessageText" && resp.StatusCode == 400 {
		desc := strings.ReplaceAll(strings.ToLower(reply.Description), "_", " ")
		switch {
		case strings.Contains(desc, "message is not modified"), strings.Contains(desc, "message not modified"):
			return nil
		case strings.Contains(desc, "message to edit not found"), strings.Contains(desc, "message not found"),
			strings.Contains(desc, "message can't be edited"), strings.Contains(desc, "message id invalid"),
			strings.Contains(desc, "message edit time expired"):
			return errPanelMissing
		}
		if params["rich_message"] != nil {
			return errPreview
		}
	}
	if e != nil || !reply.OK {
		return fmt.Errorf("Telegram %s HTTP %d", method, resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(reply.Result, out)
	}
	return nil
}
func (t *Telegram) panel(ctx context.Context, uid, id int64, text string, rows Rows) (int64, error) {
	keys, preview := rows.keyboard()
	args := Params{"chat_id": uid, "text": text, "reply_markup": Params{"inline_keyboard": keys}}
	if preview > 0 {
		args["link_preview_options"] = Params{"url": coverURL(preview, "M"), "prefer_large_media": true, "show_above_text": true}
	}
	if id > 0 {
		args["message_id"] = id
		// Prefer a real picture in the existing message. Older Bot API
		// versions and failed image fetches can use a link preview instead.
		if preview > 0 {
			rich := Params{"html": `<img src="tg://photo?id=cover"/><p>` + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>",
				"media": []Params{{"id": "cover", "media": Params{"type": "photo", "media": coverURL(preview, "M")}}}}
			e := t.call(ctx, "editMessageText", Params{"chat_id": uid, "message_id": id, "reply_markup": args["reply_markup"], "rich_message": rich}, nil)
			if e == nil {
				return id, nil
			}
			if !errors.Is(e, errPreview) && !errors.Is(e, errPanelMissing) {
				return id, e
			}
		}
		e := t.call(ctx, "editMessageText", args, nil)
		if !errors.Is(e, errPanelMissing) {
			return id, e
		}
		delete(args, "message_id")
	}
	var sent Message
	if e := t.call(ctx, "sendMessage", args, &sent); e != nil {
		return id, e
	}
	if sent.ID <= 0 {
		return id, errors.New("Telegram не вернул номер сообщения")
	}
	return sent.ID, nil
}

// Best effort only. Remove the keyboard first so even an old message that
// Telegram won't delete has no live-looking controls. Never delete by ID
// alone: verify that we could edit the previous bot menu in this chat.
func (t *Telegram) retirePanel(ctx context.Context, uid, id int64, text string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var old Message
	args := Params{"chat_id": uid, "message_id": id, "reply_markup": Params{"inline_keyboard": Rows{}}}
	if err := t.call(ctx, "editMessageReplyMarkup", args, &old); err != nil ||
		old.ID != id || old.Chat.ID != uid || old.Text != text {
		return
	}
	_ = t.call(ctx, "deleteMessage", Params{"chat_id": uid, "message_id": id}, nil)
}

func (t *Telegram) send(ctx context.Context, uid int64, text string, rows Rows) error {
	p := Params{"chat_id": uid, "text": text}
	if len(rows) > 0 {
		p["reply_markup"] = Params{"inline_keyboard": rows}
	}
	return t.call(ctx, "sendMessage", p, nil)
}
func (t *Telegram) download(ctx context.Context, d Doc, w io.Writer) error {
	var info Doc
	if e := t.call(ctx, "getFile", Params{"file_id": d.ID}, &info); e != nil {
		return e
	}
	if info.Size != 0 && info.Size != d.Size {
		return errors.New("размер файла изменился")
	}
	if t.cache != "" {
		name, err := cacheFile(t.cache, info.Path)
		if err != nil {
			return err
		}
		return copyLocal(t.cache, name, w)
	}
	req, e := http.NewRequestWithContext(ctx, "GET", t.files+info.Path, nil)
	if e != nil {
		return errors.New("ошибка пути Telegram")
	}
	resp, e := t.client.Do(req)
	if e != nil {
		return errors.New("нет соединения при загрузке")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("загрузка HTTP %d", resp.StatusCode)
	}
	if _, e = io.Copy(w, resp.Body); e != nil {
		return errors.New("загрузка прервалась, повторите отправку")
	}
	return nil
}
func cacheFile(cache, path string) (string, error) {
	prefix := "/var/lib/telegram-bot-api/"
	if cache == managedCache {
		prefix = managedCache + "/"
	}
	name, ok := strings.CutPrefix(path, prefix)
	if !ok || !filepath.IsLocal(name) {
		return "", errors.New("проверьте каталог локального API")
	}
	return name, nil
}
func copyLocal(dir, name string, w io.Writer) error {
	if !filepath.IsLocal(name) {
		return errors.New("неверный путь")
	}
	f, e := os.OpenInRoot(dir, name)
	if e != nil {
		return errors.New("файл недоступен")
	}
	defer f.Close()
	if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() {
		return errors.New("ожидался обычный файл")
	}
	_, e = io.Copy(w, f)
	return e
}
