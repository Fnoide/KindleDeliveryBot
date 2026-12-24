package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const editionPage = `Good news! We found 2 📚 on your request:

📚 ВОЙНА И МИР
Лев Толстой
Year: 2011
🌐 Russian
/book_Example1 (fb2, 1.00 MB) ↗️

📚 Война и мир
Толстой Лев
🌐 Russian
/book_Test2 (epub, 1.02 MB) ↗️`

func TestPersonalBotChat(t *testing.T) {
	s := fixture(t)
	api := &Telegram{base: "https://test.invalid/", files: "https://test.invalid/", client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/getFile":
			return response(200, `{"ok":true,"result":{"file_path":"download","file_size":4}}`), nil
		case "/download":
			return response(200, "book"), nil
		case "/sendMessage":
			return response(200, `{"ok":true,"result":{"message_id":12}}`), nil
		case "/editMessageText", "/answerCallbackQuery":
			return response(200, `{"ok":true,"result":true}`), nil
		default:
			t.Fatalf("unexpected call %s", r.URL)
		}
		return nil, nil
	})}}
	b := &Bot{s, api}
	send := func(u Update) Prefs {
		t.Helper()
		must(t, b.handle(t.Context(), u))
		p, e := s.prefs(7)
		must(t, e)
		return p
	}
	msg := Message{From: User{ID: 7}, Chat: User{ID: 7, Type: "private"}, Text: "/start"}
	p := send(Update{Message: msg})
	click := func(key string) Prefs {
		t.Helper()
		var u Update
		must(t, json.Unmarshal([]byte(`{"callback_query":{"from":{"id":7},"message":{"chat":{"type":"private","id":7},"message_id":12}}}`), &u))
		u.Callback.Data = key
		return send(u)
	}
	var forwarded Message
	must(t, json.Unmarshal([]byte(`{"from":{"id":7},"chat":{"id":7,"type":"private"},"forward_origin":{"type":"user","sender_user":{"username":"MyExampleBot","is_bot":true}}}`), &forwarded))
	forwarded.Text = editionPage
	p = send(Update{Message: forwarded})
	if p.Z == nil || p.Z.Candidate != "MyExampleBot" || p.ZName != "" || len(p.Z.Books) != 2 {
		t.Fatal(p)
	}
	connect := "z:" + p.Nonce + ":connect"
	p = click(connect)
	if p.ZName != "MyExampleBot" || !strings.Contains(p.Text, "epub, 1.02 MB") || !strings.Contains(p.Text, "2011") {
		t.Fatal(p)
	}
	other, e := s.prefs(8)
	must(t, e)
	if other.ZName != "" || other.Z != nil {
		t.Fatal("not per user")
	}
	p = click("z:" + p.Nonce + ":1")
	checkDraft := func(query string) {
		t.Helper()
		keys, _ := p.Rows.keyboard()
		link, err := url.Parse(keys[0][0]["url"].(string))
		must(t, err)
		if link.Scheme != "https" || link.Host != "t.me" || link.Path != "/MyExampleBot" || link.Query().Get("text") != query || keys[1][0]["copy_text"].(Params)["text"] != query || keys[0][0]["callback_data"] != nil {
			t.Fatal(keys)
		}
	}
	checkDraft("/book_Test2")
	msg.Text = "/zlib"
	p = send(Update{Message: msg})
	if p.Z == nil || p.ZName != "MyExampleBot" || len(p.Z.Books) != 0 {
		t.Fatal(p)
	}
	msg.Text = "Война и мир & 1812"
	p = send(Update{Message: msg})
	p = click("z:" + p.Nonce + ":language")
	p = click("z:" + p.Nonce + ":epub")
	checkDraft(msg.Text + " russian epub")
	msg.Text = "123:do-not-store"
	p = send(Update{Message: msg})
	if strings.Contains(p.Text, "do-not-store") || strings.Contains(p.Z.Query, "do-not-store") {
		t.Fatal("exposed token")
	}
	forwarded.Text = ""
	forwarded.Document = &Doc{ID: "test", Size: 4, Name: "Война_и_мир_z_library_sk,_1lib_sk,_z_lib_sk.fb2"}
	if !forwardedBook(forwarded) {
		t.Fatal("book confused with cover")
	}
	p = send(Update{ID: 65, Message: forwarded})
	if p.Panel != 12 || p.Draft == 0 || p.Z != nil || !strings.Contains(p.Text, "Война и мир.fb2") {
		t.Fatal(p)
	}
	msg.Text = "/zlib"
	p = send(Update{Message: msg})
	p = click("z:" + p.Nonce + ":unlink")
	p = click(connect)
	if p.ZName != "" || p.Z == nil || p.Z.Candidate != "" {
		t.Fatal("stale confirmation")
	}
}

func TestZManual(t *testing.T) {
	c := chat{Bot: &Bot{fixture(t), nil}, ctx: t.Context(), uid: 7}
	_, _, e := c.command("/zlib @Example_bot")
	must(t, e)
	if c.p.Z.Candidate != "Example_bot" || c.p.ZName != "" {
		t.Fatal(c.p)
	}
	_, _, e = c.click("z:" + c.p.Nonce + ":connect")
	must(t, e)
	_, _, e = c.zInput(Message{Text: editionPage})
	must(t, e)
	if len(c.p.Z.Books) != 2 || c.p.Z.Books[0].Command != "/book_Example1" || c.p.Z.Books[1].Author != "Толстой Лев" {
		t.Fatal(c.p.Z)
	}
	for _, bad := range []string{"@testBot?start=x", "https://t.me/ExampleBot", "@other", "42:secret", "my bot", "@my_bot/"} {
		if zName(bad) != "" {
			t.Fatal(bad)
		}
	}
	if len(zResults("📚 Book\n/book_a?link\n/start")) != 0 {
		t.Fatal("unexpected command")
	}
	if got := tidyBookName("my_library_title.epub"); got != "my_library_title.epub" {
		t.Fatal(got)
	}
}
