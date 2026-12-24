package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

var nextLabel = regexp.MustCompile(`(?i)^[\s()0-9]*(?:next|далее|впер[её]д|следующая)?[\s()0-9]*(?:»|>>|→|▶|➡)\x{fe0f}?$`)
var prevLabel = regexp.MustCompile(`(?i)^(?:«|<<|←|◀|⬅)\x{fe0f}?[\s()0-9]*(?:prev(?:ious)?|назад|предыдущая)?[\s()0-9]*$`)
var leftCount = regexp.MustCompile(`(?i)(?:downloads? (?:remaining|left)|осталось скачиваний)\s*[:=–-]?\s*(\d{1,5})\b`)

func pageInfo(m *tg.Message) (mtwire.Page, map[string][]byte) {
	p := mtwire.Page{ID: m.ID, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(m.Message)))}
	keys := map[string][]byte{}
	if k, ok := m.ReplyMarkup.(*tg.ReplyInlineMarkup); ok {
		for _, row := range k.Rows {
			for _, b := range row.Buttons {
				cb, ok := b.Type.(*tg.InlineButtonTypeCallback)
				if !ok || cb.RequiresPassword || len(cb.Data) == 0 || len(cb.Data) > 64 {
					continue
				}
				label := strings.TrimSpace(b.Text)
				if nextLabel.MatchString(label) {
					keys["next"] = cb.Data
					p.Next = true
				}
				if prevLabel.MatchString(label) {
					keys["prev"] = cb.Data
					p.Prev = true
				}
			}
		}
	}
	return p, keys
}
func history(ctx context.Context, c *tg.Client, peer *tg.InputPeerUser, after int) ([]*tg.Message, error) {
	r, e := c.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer, Limit: 12, MinID: after})
	if e != nil {
		return nil, e
	}
	mod, ok := r.AsModified()
	if !ok {
		return nil, nil
	}
	var result []*tg.Message
	for _, item := range mod.GetMessages() {
		m, ok := item.(*tg.Message)
		if !ok || m.ID <= after {
			continue
		}
		if p, ok := m.PeerID.(*tg.PeerUser); ok && p.UserID == peer.UserID {
			result = append(result, m)
		}
	}
	return result, nil
}
func sentID(updates tg.UpdatesClass, randomID int64) int {
	var list []tg.UpdateClass
	switch u := updates.(type) {
	case *tg.UpdateShortSentMessage:
		return u.ID
	case *tg.Updates:
		list = u.Updates
	case *tg.UpdatesCombined:
		list = u.Updates
	case *tg.UpdateShort:
		list = []tg.UpdateClass{u.Update}
	}
	for _, raw := range list {
		if u, ok := raw.(*tg.UpdateMessageID); ok && u.RandomID == randomID {
			return u.ID
		}
	}
	return 0
}
func (t *task) start(ctx context.Context, c *tg.Client, peer *tg.InputPeerUser) (int, error) {
	switch t.Action {
	case "search", "book":
		if (t.Action == "search" && !mtwire.ValidSearch(t.Query)) || (t.Action == "book" && !mtwire.ValidCommand(t.Query)) {
			return 0, hint("Недопустимый запрос.")
		}
		var raw [8]byte
		if _, e := rand.Read(raw[:]); e != nil {
			return 0, e
		}
		randomID := int64(binary.LittleEndian.Uint64(raw[:]))
		updates, e := c.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{Peer: peer, Message: t.Query, RandomID: randomID, NoWebpage: true})
		if e != nil {
			return 0, e
		}
		id := sentID(updates, randomID)
		if id <= 0 {
			return 0, hint("Telegram не подтвердил номер запроса. Не повторяйте скачивание сразу.")
		}
		return id, nil
	case "next", "prev":
		if t.Page.ID <= 0 {
			return 0, hint("Обновите поиск.")
		}
		hist, e := history(ctx, c, peer, t.Page.ID-1)
		if e != nil {
			return 0, e
		}
		for _, m := range hist {
			if m.Out || m.ID != t.Page.ID {
				continue
			}
			p, keys := pageInfo(m)
			data := keys[t.Action]
			if p.Digest != t.Page.Digest || len(data) == 0 {
				break
			}
			req := &tg.MessagesGetBotCallbackAnswerRequest{Peer: peer, MsgID: m.ID}
			req.SetData(data)
			_, e = c.MessagesGetBotCallbackAnswer(ctx, req)
			if e != nil {
				return 0, e
			}
			return m.ID - 1, nil
		}
	}
	return 0, hint("Страница выдачи изменилась. Повторите поиск.")
}
func (t *task) library(ctx context.Context, c *telegram.Client, peer *tg.InputPeerUser) error {
	id, e := t.start(ctx, c.API(), peer)
	if e != nil {
		return e
	}
	pager := t.Action == "prev" || t.Action == "next"
	var remaining string
	for i := 0; i < 15; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(min(2500, 750+250*i)) * time.Millisecond):
		}
		list, e := history(ctx, c.API(), peer, id)
		if e != nil {
			return e
		}
		for _, m := range list {
			if m.Out && !pager {
				return hint("В личном боте начат другой запрос. Повторите поиск.")
			}
		}
		for _, m := range list {
			if m.Out || m.FwdFrom.FromName != "" || m.FwdFrom.FromID != nil || m.ViaBotID != 0 {
				continue
			}
			if pager && m.ID != t.Page.ID {
				continue
			}
			if !pager {
				if reply, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && reply.ReplyToMsgID != id {
					continue
				}
			}
			if matches := leftCount.FindStringSubmatch(m.Message); len(matches) > 1 {
				remaining = matches[1]
			}
			if t.Action == "book" {
				media, ok := m.Media.(*tg.MessageMediaDocument)
				if !ok || m.Noforwards {
					continue
				}
				doc, ok := media.Document.(*tg.Document)
				if !ok || doc.Size <= 0 {
					continue
				}
				if doc.Size > t.Limit {
					return hint("Книга превышает лимит исходника на NanoPi.")
				}
				name := ""
				for _, attr := range doc.Attributes {
					if f, ok := attr.(*tg.DocumentAttributeFilename); ok {
						name = f.FileName
					}
				}
				if name == "" || len(name) > 1024 {
					return hint("Нет имени файла. Выберите другое издание.")
				}
				t.streamed = true
				if e = json.NewEncoder(os.Stdout).Encode(mtwire.Response{Name: name, Size: doc.Size, Remaining: remaining}); e != nil {
					return e
				}
				_, e = c.Download(doc.AsInputDocumentFileLocation("")).WithThreads(1).WithSize(doc.Size).Stream(ctx, os.Stdout)
				return e
			}
			if !strings.Contains(m.Message, "/book_") {
				continue
			}
			page, _ := pageInfo(m)
			if pager && page.Digest == t.Page.Digest {
				continue
			}
			return json.NewEncoder(os.Stdout).Encode(mtwire.Response{Text: m.Message, Page: page, Remaining: remaining})
		}
	}
	return hint("Персональный бот не вернул подходящий ответ. Проверьте доступ и лимит в его чате.")
}
