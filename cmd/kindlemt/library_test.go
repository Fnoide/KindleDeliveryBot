package main

import (
	"context"
	"errors"
	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"testing"
)

func TestPageButtons(t *testing.T) {
	btn := func(s string, pass bool) tg.KeyboardInlineButton {
		return tg.KeyboardInlineButton{Text: s, Type: &tg.InlineButtonTypeCallback{Data: []byte(s), RequiresPassword: pass}}
	}
	m := &tg.Message{ID: 52, Message: "result", ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{Buttons: []tg.KeyboardInlineButton{btn("« prev (1)", false), btn("(3) next »", false), btn("delete »", false), btn("»", true)}}}}}
	p, keys := pageInfo(m)
	if !p.Prev || !p.Next || string(keys["next"]) != "(3) next »" || string(keys["prev"]) != "« prev (1)" {
		t.Fatal(p, keys)
	}
	m.Message = "changed"
	p2, _ := pageInfo(m)
	if p.Digest == p2.Digest {
		t.Fatal("edited result not detected")
	}
	if sentID(&tg.UpdateShortSentMessage{ID: 27}, 5) != 27 || sentID(&tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: 28, RandomID: 5}}}, 5) != 28 {
		t.Fatal("message association")
	}
}
func TestCommandBoundary(t *testing.T) {
	for _, s := range []string{"@someone", "/book_x", "/start", "x\n/start", "http://test", ""} {
		if mtwire.ValidSearch(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"/book_", "/start", "/book_x foo", "/book_x@bot", "/book_a\n/start"} {
		if mtwire.ValidCommand(s) {
			t.Fatal(s)
		}
	}
	if !mtwire.ValidSearch("Толстой russian epub") || !mtwire.ValidCommand("/book_a1-Bb") {
		t.Fatal("bad validation")
	}
	if safe(errors.New("private data")) == "private data" {
		t.Fatal("raw error")
	}
}

type fakeRPC func(bin.Encoder, bin.Decoder) error

func (f fakeRPC) Invoke(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
	return f(in, out)
}
func TestTelegramProtocol(t *testing.T) {
	peer := &tg.InputPeerUser{UserID: 777, AccessHash: 35}
	m := &tg.Message{ID: 52, PeerID: &tg.PeerUser{UserID: 777}, Message: "results", ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{Buttons: []tg.KeyboardInlineButton{{Text: "(2) next »", Type: &tg.InlineButtonTypeCallback{Data: []byte("page-2")}}}}}}}
	clicks := 0
	api := tg.NewClient(fakeRPC(func(in bin.Encoder, out bin.Decoder) error {
		switch req := in.(type) {
		case *tg.MessagesSendMessageRequest:
			if req.Peer != peer || req.Message != "Тест" || !req.NoWebpage {
				t.Fatal("wrong request")
			}
			out.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 51}
		case *tg.MessagesGetHistoryRequest:
			if req.Peer != peer || req.MinID != 51 {
				t.Fatal("unscoped read")
			}
			out.(*tg.MessagesMessagesBox).Messages = &tg.MessagesMessages{Messages: []tg.MessageClass{&tg.Message{ID: 57, PeerID: &tg.PeerUser{UserID: 3}}, m}}
		case *tg.MessagesGetBotCallbackAnswerRequest:
			if req.Peer != peer || req.MsgID != 52 || string(req.Data) != "page-2" {
				t.Fatal("bad callback")
			}
			clicks++
		default:
			t.Fatalf("unexpected Telegram method %T", req)
		}
		return nil
	}))
	job := task{Request: mtwire.Request{Action: "search", Query: "Тест"}}
	if id, e := job.start(t.Context(), api, peer); e != nil || id != 51 {
		t.Fatal(id, e)
	}
	items, e := history(t.Context(), api, peer, 51)
	if e != nil || len(items) != 1 || items[0] != m {
		t.Fatal("foreign chat")
	}
	job.Action = "next"
	job.Page, _ = pageInfo(m)
	if _, e = job.start(t.Context(), api, peer); e != nil || clicks != 1 {
		t.Fatal(e)
	}
	m.Message = "edited"
	if _, e = job.start(t.Context(), api, peer); e == nil || clicks != 1 {
		t.Fatal("stale click")
	}
}
