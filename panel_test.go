package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A client may no longer show the panel even when Telegram accepts edits.
// Starting over must work without any response from the old message.
func TestStartRestoresPanel(t *testing.T) {
	s := fixture(t)
	draft, e := s.enqueue(7, 88, Choice{}, "draft.fb2", 4, fill)
	must(t, e)
	job, e := s.enqueue(7, 89, choice, "queued.fb2", 4, fill)
	must(t, e)
	old := Prefs{Panel: 41, Text: "Старое меню", Rows: Rows{home}, Favorites: map[string]Choice{"pw": choice},
		Draft: draft, Kind: "book", WaitCover: true}
	must(t, s.save(7, old))

	var mu sync.Mutex
	var calls []string
	next := 99
	var menu string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var args struct {
			UID  int64 `json:"chat_id"`
			ID   int64 `json:"message_id"`
			Text string
		}
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			t.Error(err)
		}
		if r.URL.Path == "/answerCallbackQuery" {
			io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		if args.UID != 7 {
			t.Error("wrong chat", args.UID)
		}
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, fmt.Sprintf("%s:%d", r.URL.Path, args.ID))
		switch r.URL.Path {
		case "/sendMessage":
			if !strings.Contains(args.Text, "Отправить на Kindle") {
				t.Error(args.Text)
			}
			menu = args.Text
			next += 2
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, next)
		case "/editMessageReplyMarkup":
			if args.ID == 41 {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"ok":false,"description":"Bad Request: message to edit not found"}`)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"chat":{"id":7},"message_id":101,"text":%q}}`, menu)
		case "/deleteMessage":
			// Failure to delete an expired menu must not undo the switch.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"description":"Bad Request: message can't be deleted"}`)
		case "/editMessageText":
			io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	b := &Bot{s, &Telegram{base: srv.URL + "/", client: srv.Client()}}
	msg := Message{From: User{ID: 7}, Chat: User{7, "private"}, ID: 100, Text: "/start"}
	must(t, b.handle(t.Context(), Update{ID: 90, Message: msg}))
	p, e := s.prefs(7)
	must(t, e)
	if p.Panel != 101 || p.WaitCover || p.Favorites["pw"] != choice || p.Rows[0][0].Data != fmt.Sprintf("resume:%d", draft) {
		t.Fatalf("unrecovered panel: %+v", p)
	}
	// A late tap on the obsolete panel must not affect the new menu.
	click := func(id int64, data string) {
		var u Update
		raw := fmt.Sprintf(`{"callback_query":{"data":%q,"from":{"id":7},"message":{"message_id":%d,"chat":{"type":"private","id":7}}}}`, data, id)
		must(t, json.Unmarshal([]byte(raw), &u))
		must(t, b.handle(t.Context(), u))
	}
	click(41, "home")
	click(101, "help")
	click(101, "home")
	msg.Text = " /start@KindleDeliveryBot resume "
	msg.ID = 102
	must(t, b.handle(t.Context(), Update{ID: 91, Message: msg}))
	p, e = s.prefs(7)
	must(t, e)
	if p.Panel != 103 {
		t.Fatal("second restart", p.Panel)
	}
	click(103, p.Rows[0][0].Data)
	p, e = s.prefs(7)
	must(t, e)
	if p.Draft != draft || !strings.Contains(p.Text, "draft.fb2") {
		t.Fatal("lost draft")
	}
	j, e := s.claim()
	must(t, e)
	if j.ID != job {
		t.Fatal("lost queue")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/sendMessage:0", "/editMessageReplyMarkup:41", "/editMessageText:101", "/editMessageText:101",
		"/sendMessage:0", "/editMessageReplyMarkup:101", "/deleteMessage:101", "/editMessageText:103"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls: %v", calls)
	}
}

func TestStartSendFailureKeepsOldPanel(t *testing.T) {
	s := fixture(t)
	old := Prefs{Panel: 77, Text: "Книга", Rows: Rows{home}, Watch: 10}
	must(t, s.save(7, old))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sendMessage" {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"ok":false,"description":"Too Many Requests"}`)
	}))
	defer srv.Close()
	b := &Bot{s, &Telegram{base: srv.URL + "/", client: srv.Client()}}
	msg := Message{From: User{ID: 7}, Chat: User{7, "private"}, Text: "/start"}
	if err := b.handle(t.Context(), Update{Message: msg}); err == nil {
		t.Fatal("send unexpectedly succeeded")
	}
	p, e := s.prefs(7)
	must(t, e)
	if p.Panel != old.Panel || p.Text != old.Text || p.Watch != old.Watch || p.Rows[0][0] != home[0] {
		t.Fatalf("lost previous menu: %+v", p)
	}
}

func TestRetirePanelRequiresMatchingMenu(t *testing.T) {
	for _, result := range []string{
		`{"chat":{"id":8},"message_id":51,"text":"Меню"}`,
		`{"chat":{"id":7},"message_id":52,"text":"Меню"}`,
		`{"chat":{"id":7},"message_id":51,"text":"Другое сообщение"}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/editMessageReplyMarkup" {
				t.Error("attempted to delete an unverified message")
			}
			fmt.Fprintf(w, `{"ok":true,"result":%s}`, result)
		}))
		api := Telegram{base: srv.URL + "/", client: srv.Client()}
		api.retirePanel(t.Context(), 7, 51, "Меню")
		srv.Close()
	}
}

func TestMissingPanelAutoRecovery(t *testing.T) {
	s := fixture(t)
	must(t, s.save(7, Prefs{Panel: 77, Text: "Старое меню", Rows: Rows{home}}))
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var args struct {
			ID int64 `json:"message_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, fmt.Sprintf("%s:%d", r.URL.Path, args.ID))
		if args.ID == 77 {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"description":"Bad Request: MESSAGE_NOT_FOUND"}`)
			return
		}
		io.WriteString(w, `{"ok":true,"result":{"message_id":99}}`)
	}))
	defer srv.Close()
	b := &Bot{s, &Telegram{base: srv.URL + "/", client: srv.Client()}}
	for _, cmd := range []string{"/queue", "/help"} {
		must(t, b.handle(t.Context(), Update{Message: Message{From: User{ID: 7}, Chat: User{7, "private"}, Text: cmd}}))
	}
	p, e := s.prefs(7)
	must(t, e)
	mu.Lock()
	defer mu.Unlock()
	if p.Panel != 99 || !slices.Equal(calls, []string{"/editMessageText:77", "/sendMessage:0", "/editMessageText:99"}) {
		t.Fatal(p.Panel, calls)
	}
}
