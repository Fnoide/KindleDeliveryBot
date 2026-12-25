package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"testing"
	"time"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// Exercise gotd's login flow without a network connection or a Telegram account.
func TestLoginPublishesQRBeforeConfirmation(t *testing.T) {
	job := task{Request: mtwire.Request{Dir: t.TempDir(), Ticket: "local-test", AppID: 42, Hash: "dummy"}}
	loggedIn := make(chan struct{}, 1)
	calls := 0
	api := tg.NewClient(fakeRPC(func(in bin.Encoder, out bin.Decoder) error {
		req, ok := in.(*tg.AuthExportLoginTokenRequest)
		if !ok || req.APIID != job.AppID || req.APIHash != job.Hash {
			t.Fatal("unexpected login request")
		}
		calls++
		box := out.(*tg.AuthLoginTokenBox)
		if calls == 1 {
			box.LoginToken = &tg.AuthLoginToken{Token: bytes.Repeat([]byte{1}, 32), Expires: int(time.Now().Unix()) + 25}
			loggedIn <- struct{}{}
			return nil
		}
		status := mtwire.Read[mtwire.Status](job.Dir, "status.json")
		if !status.Busy || status.Password || status.Ticket != job.Ticket || status.Expires <= time.Now().Unix() {
			t.Fatal("missing pending login status")
		}
		data, err := base64.StdEncoding.DecodeString(status.QR)
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil || im.Bounds().Dx() == 0 || im.Bounds().Dx() != im.Bounds().Dy() {
			t.Fatal("invalid QR image")
		}
		box.LoginToken = &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{}}
		return nil
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := job.login(ctx, api, nil, loggedIn); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("login was not confirmed")
	}
}
