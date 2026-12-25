package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func response(status int, text string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(text))}
}

// Exercise the pinned client's actual HTTP operations without credentials or network.
func fakeLogin(t *testing.T, dir string) string {
	t.Helper()
	secret, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	private := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(secret)})
	tmp := t.TempDir()
	req, err := loginStart(tmp)
	must(t, err)
	id := req["login"].(string)
	url := "https://www.amazon.com/gp/sendtokindle?openid.oa2.authorization_code=example"
	if !strings.HasPrefix(req["url"].(string), "https://www.amazon.com/ap/signin?") {
		t.Fatal("unexpected login origin")
	}
	h := &http.Client{Transport: amazonTransport{roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/auth/token":
			var body map[string]string
			must(t, json.NewDecoder(r.Body).Decode(&body))
			if body["code_verifier"] == "" || body["source_token"] != "example" {
				t.Fatal("login request")
			}
			return response(200, `{"access_token":"fake-access"}`), nil
		case "/FirsProxy/registerDeviceWithToken":
			return response(200, fmt.Sprintf("<response><device_private_key>%s</device_private_key><adp_token>PrivatePassword</adp_token></response>", private)), nil
		}
		t.Fatal("unexpected call")
		return nil, nil
	})}}
	if _, err = completeLogin(t.Context(), dir, tmp, id, strings.Replace(url, "amazon.com", "example.org", 1), h); err == nil {
		t.Fatal("foreign redirect")
	}
	account, err := completeLogin(t.Context(), dir, tmp, id, url, h)
	must(t, err)
	if _, err = completeLogin(t.Context(), dir, tmp, id, url, h); err == nil {
		t.Fatal("replayed link")
	}
	return account
}
func TestDirectSend(t *testing.T) {
	dir := t.TempDir()
	id := fakeLogin(t, dir)
	client, err := loadAccount(dir, id)
	must(t, err)
	name := filepath.Join(dir, "book")
	f, err := os.Create(name)
	must(t, err)
	must(t, f.Truncate(amazonLimit))
	must(t, f.Close())
	var calls int
	client.SetHTTPClient(&http.Client{Transport: amazonTransport{roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Path {
		case "/import/upload-url":
			return response(200, `{"uploadUrl":"https://books.s3.amazonaws.com/upload","stkToken":"dummy"}`), nil
		case "/upload":
			if r.Method != "PUT" || r.ContentLength != amazonLimit || r.Header.Get("X-ADP-Authentication-Token") != "" {
				t.Fatal("wrong upload")
			}
			n, err := io.Copy(io.Discard, r.Body)
			must(t, err)
			if n != amazonLimit {
				t.Fatal(n)
			}
			return response(200, ""), nil
		case "/import/kindle-doc/send-to-kindle":
			var body struct {
				TargetDevices    []string
				Archive          bool
				DocumentMetadata struct{ InputFormat, Title string }
			}
			must(t, json.NewDecoder(r.Body).Decode(&body))
			if len(body.TargetDevices) != 1 || body.TargetDevices[0] != "PW12" || !body.Archive || body.DocumentMetadata.InputFormat != "pdf" || body.DocumentMetadata.Title != "Том 1" {
				t.Fatal(body)
			}
			return response(200, `{"sku":"test"}`), nil
		}
		t.Fatal("unexpected endpoint")
		return nil, nil
	})}})
	j := Job{Dest: testDevice, Output: "Том 1.pdf"}
	must(t, sendDocument(t.Context(), client, j, name))
	must(t, os.Truncate(name, amazonLimit+1))
	if sendDocument(t.Context(), client, j, name) != errTooBig {
		t.Fatal("limit")
	}
	j.Dest.Serial = ""
	if sendDocument(t.Context(), client, j, name) == nil || calls != 3 {
		t.Fatal("sent to all devices")
	}
}
func TestLuCIFile(t *testing.T) {
	file := luciFile(t)
	dir := filepath.Join(filepath.Dir(file), "amazon")
	id := fakeLogin(t, dir)
	settings := rpcTest(t, file, "get", rpcRequest{})
	c, err := parseConfig([]byte(settings["settings"].(string)))
	must(t, err)
	k := targetID(id, "reader")
	c.Targets = map[string]Dest{k: {Account: id, Serial: "reader", Label: "Reader"}}
	data, err := json.Marshal(c)
	must(t, err)
	reply := rpcTest(t, file, "save", rpcRequest{Settings: string(data), Revision: settings["revision"].(string)})
	if reply["error"] != nil {
		t.Fatal(reply["error"])
	}
	p := setupRequest{Choice: Choice{Target: k, Mode: "manga"}, Name: "comic.cbz", Size: 4}
	task, err := uploadAction(t.Context(), file, "prepare", p)
	must(t, err)
	p.ID = task["id"].(string)
	path := task["path"].(string)
	must(t, os.WriteFile(path, []byte("bad"), 0600))
	if _, err = uploadAction(t.Context(), file, "upload", p); err == nil {
		t.Fatal("short upload")
	}
	must(t, os.WriteFile(path, []byte("book"), 0600))
	_, err = uploadAction(t.Context(), file, "upload", p)
	must(t, err)
	if _, err = uploadAction(t.Context(), file, "upload", p); err == nil {
		t.Fatal("replayed upload")
	}
	s, err := openStore(c)
	must(t, err)
	defer s.Close()
	j, err := s.claim()
	must(t, err)
	if j.Output != "comic.pdf" || j.UID != c.Users[0] || !c.enabled(j.Dest) {
		t.Fatal(j)
	}
	p.Choice.Mode = "cover"
	p.Name = "a.epub"
	img := testCover(t)
	p.CoverSize = int64(len(img))
	task, err = uploadAction(t.Context(), file, "prepare", p)
	must(t, err)
	p.ID = task["id"].(string)
	path = task["path"].(string)
	coverPath := task["cover_path"].(string)
	must(t, os.WriteFile(path, []byte("book"), 0600))
	must(t, os.WriteFile(coverPath, make([]byte, len(img)), 0600))
	if _, err = uploadAction(t.Context(), file, "upload", p); err == nil {
		t.Fatal("invalid image accepted")
	}
	must(t, os.WriteFile(coverPath, img, 0600))
	_, err = uploadAction(t.Context(), file, "upload", p)
	must(t, err)
	j, err = s.claim()
	must(t, err)
	if j.Mode != "cover" || len(j.Cover) == 0 {
		t.Fatal("missing LuCI cover")
	}
	if _, err = os.Stat(coverPath); !os.IsNotExist(err) {
		t.Fatal("temporary cover left behind")
	}
	mockLibrary(t)
	p.CoverSize = 0
	p.Name = "a.fb2"
	p.Choice.Mode = "epub"
	p.Size = int64(len(catalogFB2))
	task, err = uploadAction(t.Context(), file, "stage", p)
	must(t, err)
	p.ID = task["id"].(string)
	path = task["path"].(string)
	must(t, os.WriteFile(path, []byte(catalogFB2), 0600))
	result, err := uploadAction(t.Context(), file, "book-info", p)
	must(t, err)
	p.Query = result["query"].(coverQuery)
	call := func(action string) Params {
		t.Helper()
		payload, err := json.Marshal(p)
		must(t, err)
		got, err := rpcCall(t.Context(), file, "setup", rpcRequest{Settings: string(payload), Action: action})
		must(t, err)
		return got
	}
	p.Work = call("cover-search")["results"].(coverResults).Work
	hits := call("cover-editions")["results"].(coverResults).Hits
	if len(hits) != 2 {
		t.Fatal(hits)
	}
	p.CoverID = hits[1].ID
	p.CoverSize = 1
	if _, err = uploadAction(t.Context(), file, "upload", p); err == nil {
		t.Fatal("two covers accepted")
	}
	p.CoverSize = 0
	call("upload")
	j, err = s.claim()
	must(t, err)
	if len(j.Cover) == 0 || j.Output != "a.epub" {
		t.Fatal("missing online cover")
	}
	p.Query = coverQuery{Title: "Дюна", Author: "Герберт"}
	p.Source = "apple"
	hits = call("cover-search")["results"].(coverResults).Hits
	if len(hits) != 1 || hits[0].Ref != testAppleRef || hits[0].Thumb != imageURL(testAppleRef, false) {
		t.Fatal(hits)
	}
	p.Name = "b.epub"
	p.Choice.Mode = "cover"
	p.CoverRef = hits[0].Ref
	if _, err = uploadAction(t.Context(), file, "prepare", p); err == nil {
		t.Fatal("two web sources accepted")
	}
	p.CoverID = 0
	p.CoverSize = 256
	if _, err = uploadAction(t.Context(), file, "prepare", p); err == nil {
		t.Fatal("manual and web covers accepted")
	}
	p.CoverSize = 0
	p.CoverRef = "https://example.org/1.jpg"
	if _, err = uploadAction(t.Context(), file, "prepare", p); err == nil {
		t.Fatal("arbitrary URL accepted")
	}
	p.CoverRef = hits[0].Ref
	task = call("prepare")
	p.ID = task["id"].(string)
	must(t, os.WriteFile(task["path"].(string), []byte(catalogFB2), 0600))
	call("upload")
	j, err = s.claim()
	must(t, err)
	if len(j.Cover) == 0 || j.Mode != "cover" {
		t.Fatal("Apple image missing")
	}
	p.Name = "a.epub"
	p.Choice.Mode = "keep"
	if _, err = uploadAction(t.Context(), file, "prepare", p); err == nil {
		t.Fatal("cover on unchanged upload")
	}
	if _, err = amazonSetup(context.Background(), file, "forget", setupRequest{ID: "../config"}); err == nil {
		t.Fatal("invalid id")
	}
	if _, err = amazonSetup(t.Context(), file, "forget", setupRequest{ID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err = loadConfig(file); err == nil {
		t.Fatal("forgotten account still valid")
	}
}
