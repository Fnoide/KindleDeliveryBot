package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveCoverSources(t *testing.T) {
	if os.Getenv("KINDLEBOT_LIVE_COVERS") != "1" {
		t.Skip("opt-in external catalogue checks")
	}
	for _, tc := range []struct {
		source string
		q      coverQuery
	}{
		{"apple", coverQuery{Title: "Дюна", Author: "Герберт"}},
		{"wiki", coverQuery{Title: "Война и мир", Author: "Лев Толстой"}},
		{"wiki", coverQuery{Title: "War and Peace"}},
	} {
		t.Run(tc.source, func(t *testing.T) {
			res, err := catalog.find(t.Context(), tc.q, tc.source, coverKeys{})
			must(t, err)
			if len(res.Hits) == 0 {
				t.Fatalf("no matches for %q, unavailable %v", tc.q.Title, res.Unavailable)
			}
			var img []byte
			for _, h := range res.Hits[:min(3, len(res.Hits))] {
				img, err = catalog.download(t.Context(), h.key())
				if err == nil {
					break
				}
			}
			must(t, err)
			t.Logf("%s · %d hits, JPEG %d bytes", tc.q.Title, len(res.Hits), len(img))
		})
	}
}

const testAppleRef = "apple:is1-ssl.mzstatic.com/image/thumb/Publication/a.jpg"
const appleReply = `{"results":[
	{"trackName":"Дюна","artistName":"Герберт","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/Publication/a.jpg/100x100bb.jpg"},
	{"trackName":"Дюна","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/Publication/a.jpg/100x100bb.jpg"},
	{"trackName":"Дюна","artworkUrl100":"https://is1-ssl.mzstatic.com.example.org/image/thumb/Publication/b.jpg/100x100bb.jpg"},
	{"trackName":"Дети Дюны","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/Publication/c.jpg/100x100bb.jpg"}]}`

func TestCombinedCatalogues(t *testing.T) {
	keys := coverKeys{Google: "test-google", Hardcover: "test-hc"}
	l := &library{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		google, hc := r.Header.Get("X-Goog-Api-Key"), r.Header.Get("Authorization")
		if r.URL.Scheme != "https" || strings.Contains(r.URL.String(), "test-") ||
			(google != "" && r.URL.Host != "www.googleapis.com") || (hc != "" && r.URL.Host != "api.hardcover.app") {
			t.Error("wrong credentials destination")
		}
		switch r.URL.Host + r.URL.Path {
		case "openlibrary.org/search.json":
			var docs []Params
			for i := 1; i <= 20; i++ {
				docs = append(docs, Params{"title": "Дюна", "cover_i": i})
			}
			data, _ := json.Marshal(Params{"docs": docs})
			return response(200, string(data)), nil
		case "itunes.apple.com/search":
			if r.URL.Query().Get("term") != "Дюна Герберт" {
				t.Error("wrong title")
			}
			return response(200, appleReply), nil
		case "www.wikidata.org/w/api.php":
			q := r.URL.Query()
			if q.Get("action") == "wbsearchentities" {
				if q.Get("language") != "ru" || q.Get("search") != "Дюна" {
					t.Error("wrong wiki language or label")
				}
				return response(200, `{"search":[{"id":"Q1","label":"Дюна"},{"id":"Q2","label":"Дюна"},{"id":"x&test"}]}`), nil
			}
			if q.Get("ids") != "Q1|Q2" {
				t.Error("wrong entity IDs")
			}
			return response(200, `{"entities":{
				"Q1":{"claims":{"P31":[{"mainsnak":{"datavalue":{"value":{"id":"Q11424"}}}}],"P18":[{"mainsnak":{"datavalue":{"value":"movie.jpg"}}}]}},
				"Q2":{"claims":{"P31":[{"mainsnak":{"datavalue":{"value":{"id":"Q8261"}}}}],"P18":[{"mainsnak":{"datavalue":{"value":"First edition.jpg"}}}]}}
			}}`), nil
		case "www.googleapis.com/books/v1/volumes":
			if google != keys.Google || !strings.Contains(r.URL.Query().Get("q"), "inauthor:Герберт") {
				t.Error("wrong Google request")
			}
			return response(200, `{"items":[{"id":"good_1","volumeInfo":{"title":"Дюна","authors":["Герберт"],"imageLinks":{"thumbnail":"http://example.org/a.jpg"}}},{"id":"missing","volumeInfo":{}}]}`), nil
		case "api.hardcover.app/v1/graphql":
			if hc != "Bearer "+keys.Hardcover || r.Method != "POST" {
				t.Error("wrong Hardcover auth")
			}
			var payload struct {
				Query     string
				Variables Params
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil {
				t.Error("invalid GraphQL")
			}
			if payload.Variables["q"] == "Дюна Герберт" {
				return response(200, `{"data":{"search":{"ids":["12",34]}}}`), nil
			}
			if payload.Variables["first"] != float64(12) {
				t.Error("wrong edition")
			}
			return response(200, `{"data":{"books":[{"id":12,"title":"Дюна","cached_image":{"url":"https://images.hardcover.app/external_data/cover.jpg"}}],"editions":[{"id":56,"title":"Дюна","cached_image":{"url":"https://images.hardcover.app/external_data/cover.jpg"}}]}}`), nil
		default:
			t.Error("unexpected request during metadata lookup", r.URL.Host)
		}
		return response(404, ""), nil
	})}}
	res, e := l.find(t.Context(), coverQuery{Title: "Дюна", Author: "Герберт"}, "all", keys)
	must(t, e)
	want := []string{"1", testAppleRef, "wiki:First_edition.jpg", "google:good_1", "hardcover:external_data/cover.jpg", "2", "3"}
	if len(res.Hits) != searchLimit || len(res.Unavailable) > 0 {
		t.Fatal(res)
	}
	for i, ref := range want {
		if h := res.Hits[i]; h.key() != ref || imageURL(h.key(), false) == "" || h.Thumb != "" {
			t.Fatal(i, h)
		}
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "test-") || strings.Contains(string(raw), "example.org") {
		t.Fatal("untrusted URL or secret in result")
	}
}

func TestCatalogLimitsAndPartialFailure(t *testing.T) {
	l := &library{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "openlibrary.org":
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "www.wikidata.org":
			return response(200, strings.Repeat("x", 257*1024)), nil
		case "itunes.apple.com":
			return response(200, appleReply), nil
		case "www.googleapis.com":
			return response(429, `{"error":"private response"}`), nil
		default:
			t.Error("unexpected source", r.URL.Host)
		}
		return response(500, ""), nil
	})}}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	q := coverQuery{Title: "Дюна"}
	res, e := l.find(ctx, q, "all", coverKeys{Google: "test-key"})
	must(t, e)
	if len(res.Hits) != 1 || res.Hits[0].Ref != testAppleRef || strings.Join(res.Unavailable, ",") != "Open Library,Wikidata,Google Books" {
		t.Fatal(res)
	}
	for _, src := range []string{"google", "hardcover", "http://bad.example"} {
		if _, err := l.find(t.Context(), q, src, coverKeys{}); err == nil {
			t.Fatal("accepted unavailable source")
		}
	}
	if _, err := l.find(t.Context(), coverQuery{ISBN: "9780140447934"}, "wiki", coverKeys{}); err == nil {
		t.Fatal("Wikidata requires title")
	}
}

func TestCoverReferenceValidation(t *testing.T) {
	for _, ref := range []string{"0", "10000000000", "https://example.org/1.jpg", "apple:localhost/image/thumb/a", "apple:is1-ssl.mzstatic.com.evil.example/image/thumb/1", "apple:is1.mzstatic.com:80/image/thumb/1", "apple:is1.mzstatic.com/image/thumb/../1", "google:X&url=x", "wiki:../1.jpg", "wiki:a.svg", "wiki:test%3F.jpg", "hardcover://other/1.jpg", "hardcover:x.jpg?x", "hardcover:a/../../b.png"} {
		if imageURL(ref, true) != "" {
			t.Error("invalid reference", ref)
		}
	}
	for _, tc := range []struct {
		from, to string
		allowed  bool
	}{
		{"https://www.googleapis.com/books/v1/volumes", "https://books.google.com", false},
		{"https://api.hardcover.app/v1/graphql", "https://images.hardcover.app", false},
		{"https://covers.openlibrary.org", "https://ia.example.archive.org/file.jpg", true},
		{"https://is1-ssl.mzstatic.com", "https://is2-ssl.mzstatic.com/image/thumb/1", true},
		{"https://commons.wikimedia.org", "https://upload.wikimedia.org/image", true},
		{"https://commons.wikimedia.org", "https://upload.wikimedia.org.other.test/image", false},
		{"https://commons.wikimedia.org", "http://upload.wikimedia.org/image", false},
		{"https://books.google.com", "https://127.0.0.1/xx", false},
	} {
		from, _ := http.NewRequest("GET", tc.from, nil)
		to, _ := http.NewRequest("GET", tc.to, nil)
		if (catalogRedirect(to, []*http.Request{from}) == nil) != tc.allowed {
			t.Errorf("redirect %s to %s", tc.from, tc.to)
		}
	}
}

func TestCoverKeySettings(t *testing.T) {
	file := luciFile(t)
	state := rpcTest(t, file, "get", rpcRequest{})
	save := func(k coverKeys) {
		c, err := parseConfig([]byte(state["settings"].(string)))
		must(t, err)
		if c.CoverKeys != (coverKeys{}) {
			t.Fatal("keys visible")
		}
		c.CoverKeys = k
		raw, err := json.Marshal(c)
		must(t, err)
		state = rpcTest(t, file, "save", rpcRequest{Settings: string(raw), Revision: state["revision"].(string)})
		if state["error"] != nil {
			t.Fatal(state["error"])
		}
	}
	save(coverKeys{Google: "SecretToken-google", Hardcover: "Bearer PrivatePassword.token"})
	save(coverKeys{})
	got, err := readConfig(file, true)
	must(t, err)
	if got.CoverKeys.Google != "SecretToken-google" || got.CoverKeys.Hardcover != "PrivatePassword.token" || len(state["cover_sources"].([]any)) != 5 {
		t.Fatal("hidden key lost")
	}
	save(coverKeys{ClearGoogle: true, ClearHardcover: true})
	got, err = readConfig(file, true)
	must(t, err)
	if got.CoverKeys != (coverKeys{}) || len(state["cover_sources"].([]any)) != 3 {
		t.Fatal("keys not removed")
	}
	bad := coverKeys{Google: "x\nHeader: no"}
	if bad.merge(coverKeys{}) == nil {
		t.Fatal("invalid header value accepted")
	}
}

func TestISBNSourceRouting(t *testing.T) {
	const code = "9785040118311"
	l := &library{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		switch r.URL.Host {
		case "openlibrary.org":
			if q.Get("isbn") != code || q.Has("title") {
				t.Error("wrong Open Library ISBN")
			}
			return response(200, `{"docs":[]}`), nil
		case "itunes.apple.com":
			if q.Get("term") != code {
				t.Error("wrong Apple ISBN")
			}
			return response(200, appleReply), nil
		case "www.googleapis.com":
			if q.Get("q") != "isbn:"+code {
				t.Error("wrong Google ISBN")
			}
			return response(200, `{"totalItems":0}`), nil
		case "api.hardcover.app":
			var payload struct {
				Query     string
				Variables Params
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || !strings.Contains(payload.Query, "isbn_13") || payload.Variables["isbn"] != code {
				t.Error("wrong Hardcover ISBN")
			}
			return response(200, `{"data":{"editions":[{"title":"Дюна","cached_image":{"url":"https://images.hardcover.app/editions/1.jpg"}}]}}`), nil
		default:
			t.Error("unexpected ISBN request", r.URL.Host)
		}
		return response(404, ""), nil
	})}}
	res, e := l.find(t.Context(), parseQuery("978-5-04-011831-1"), "all", coverKeys{Google: "test-google", Hardcover: "test-hc"})
	must(t, e)
	if len(res.Unavailable) > 0 || len(res.Hits) != 3 || res.Hits[1].source() != "hardcover" {
		t.Fatal(res)
	}
}
