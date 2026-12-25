package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

func (q coverQuery) terms() string {
	if q.Title == "" {
		return q.ISBN
	}
	return strings.TrimSpace(q.Title + " " + q.Author)
}

func (l *library) apple(ctx context.Context, q coverQuery) (coverResults, error) {
	var r coverResults
	params := url.Values{"media": {"ebook"}, "term": {q.terms()}, "limit": {"10"}}
	raw, e := l.get(ctx, "https://itunes.apple.com/search?"+params.Encode(), mib)
	var reply struct {
		Results []struct{ TrackName, ArtistName, ArtworkURL100 string }
	}
	if e != nil || json.Unmarshal(raw, &reply) != nil || reply.Results == nil {
		return r, errCatalog
	}
	for _, b := range reply.Results {
		u, e := url.Parse(b.ArtworkURL100)
		if e != nil || u.Scheme != "https" || u.User != nil || !appleHost.MatchString(u.Host) || !strings.HasSuffix(u.Path, "/100x100bb.jpg") {
			continue
		}
		r.candidate("apple:"+u.Host+strings.TrimSuffix(u.Path, "/100x100bb.jpg"), b.TrackName, b.ArtistName)
	}
	r.preferTitle(q.Title)
	return r, nil
}

// When exact matches exist keep their editions and drop sequels and box sets.
func (r *coverResults) preferTitle(title string) {
	if title == "" {
		return
	}
	match := func(h coverHit) bool { return strings.EqualFold(strings.TrimSpace(h.Title), title) }
	if slices.ContainsFunc(r.Hits, match) {
		r.Hits = slices.DeleteFunc(r.Hits, func(h coverHit) bool { return !match(h) })
	}
}

func (l *library) google(ctx context.Context, q coverQuery, key string) (coverResults, error) {
	var r coverResults
	query := "isbn:" + q.ISBN
	if q.Title != "" {
		query = "intitle:" + q.Title
		if q.Author != "" {
			query += " inauthor:" + q.Author
		}
	}
	params := url.Values{"q": {query}, "maxResults": {"10"}, "fields": {"totalItems,items(id,volumeInfo(title,authors,imageLinks))"}}
	req, e := http.NewRequestWithContext(ctx, "GET", "https://www.googleapis.com/books/v1/volumes?"+params.Encode(), nil)
	if e != nil {
		return r, errCatalog
	}
	req.Header.Set("X-Goog-Api-Key", key)
	raw, e := l.read(req, mib)
	var reply struct {
		TotalItems *int
		Items      []struct {
			ID         string
			VolumeInfo struct {
				Title      string
				Authors    []string
				ImageLinks map[string]string
			}
		}
	}
	if e != nil || json.Unmarshal(raw, &reply) != nil || reply.TotalItems == nil && reply.Items == nil {
		return r, errCatalog
	}
	for _, b := range reply.Items {
		v := b.VolumeInfo
		if len(v.ImageLinks) == 0 {
			continue
		}
		// Generate the content URL from the volume ID, not arbitrary image links.
		r.candidate("google:"+b.ID, v.Title, strings.Join(v.Authors, ", "))
	}
	r.preferTitle(q.Title)
	return r, nil
}

var wikiID = regexp.MustCompile(`^Q[1-9][0-9]{0,11}$`)

type wikiClaim struct {
	Rank     string
	MainSnak struct {
		DataValue struct{ Value json.RawMessage }
	}
}

func literaryWork(types []wikiClaim) bool {
	for _, c := range types {
		var item struct{ ID string }
		if c.Rank == "deprecated" || json.Unmarshal(c.MainSnak.DataValue.Value, &item) != nil {
			continue
		}
		switch item.ID {
		case "Q7725634", "Q571", "Q47461344", "Q8261", "Q5185279", "Q149989", "Q3331189":
			return true
		}
	}
	return false
}

// Wikidata searches labels, not full author/title combinations. P31 keeps
// films, people and places with the same name out of the results.
func (l *library) wiki(ctx context.Context, q coverQuery) (coverResults, error) {
	var r coverResults
	lang := "en"
	if strings.IndexFunc(q.Title, func(ch rune) bool { return unicode.Is(unicode.Cyrillic, ch) }) >= 0 {
		lang = "ru"
	}
	const api = "https://www.wikidata.org/w/api.php?"
	params := url.Values{"action": {"wbsearchentities"}, "format": {"json"}, "language": {lang}, "uselang": {lang}, "search": {q.Title}, "limit": {"7"}}
	raw, e := l.get(ctx, api+params.Encode(), 256*1024)
	var result struct {
		Search []struct{ ID, Label, Description string }
	}
	if e != nil || json.Unmarshal(raw, &result) != nil || result.Search == nil {
		return r, errCatalog
	}
	var ids []string
	for _, it := range result.Search {
		if wikiID.MatchString(it.ID) && len(ids) < 7 {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return r, nil
	}
	params = url.Values{"action": {"wbgetentities"}, "format": {"json"}, "props": {"claims"}, "ids": {strings.Join(ids, "|")}}
	raw, e = l.get(ctx, api+params.Encode(), 2*mib)
	var data struct {
		Entities map[string]struct {
			Claims struct{ P31, P18 []wikiClaim }
		}
	}
	if e != nil || json.Unmarshal(raw, &data) != nil || data.Entities == nil {
		return r, errCatalog
	}
	for _, it := range result.Search {
		c := data.Entities[it.ID].Claims
		if !literaryWork(c.P31) {
			continue
		}
		for _, p := range c.P18 {
			var file string
			if p.Rank != "deprecated" && json.Unmarshal(p.MainSnak.DataValue.Value, &file) == nil {
				r.candidate("wiki:"+strings.ReplaceAll(file, " ", "_"), it.Label, it.Description)
			}
		}
	}
	r.preferTitle(q.Title)
	return r, nil
}

type hardcoverBook struct {
	ID    int
	Title string
	Image struct{ URL string } `json:"cached_image"`
}

func (r *coverResults) hardcoverImage(b hardcoverBook) {
	u, err := url.Parse(b.Image.URL)
	if err == nil && u.Scheme == "https" && u.Host == "images.hardcover.app" && u.User == nil {
		r.candidate("hardcover:"+strings.TrimPrefix(u.Path, "/"), b.Title, "")
	}
}

// Search IDs first, then fetch the corresponding books in one GraphQL
// request. API credentials are only sent to this fixed endpoint.
func (l *library) hardcover(ctx context.Context, q coverQuery, token string) (coverResults, error) {
	var r coverResults
	var reply struct {
		Errors []json.RawMessage
		Data   *struct {
			Search   *struct{ IDs []json.Number }
			Books    []hardcoverBook
			Editions []hardcoverBook
		}
	}
	request := func(query string, variables Params) error {
		body, err := json.Marshal(Params{"query": query, "variables": variables})
		if err != nil {
			return errCatalog
		}
		req, err := http.NewRequestWithContext(ctx, "POST", "https://api.hardcover.app/v1/graphql", bytes.NewReader(body))
		if err != nil {
			return errCatalog
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		raw, err := l.read(req, mib)
		reply.Data = nil
		if err != nil || json.Unmarshal(raw, &reply) != nil || len(reply.Errors) != 0 || reply.Data == nil {
			return errCatalog
		}
		return nil
	}
	if q.Title == "" {
		field := "isbn_13"
		if len(q.ISBN) == 10 {
			field = "isbn_10"
		}
		if err := request("query ($isbn: String!) { editions(where: { "+field+": { _eq: $isbn } }, limit: 8) { id title cached_image } }", Params{"isbn": q.ISBN}); err != nil {
			return r, err
		}
		for _, b := range reply.Data.Editions {
			r.hardcoverImage(b)
		}
		return r, nil
	}
	if err := request(`query ($q: String!) { search(query: $q, per_page: 8, page: 1, query_type: "Book") { ids } }`, Params{"q": q.terms()}); err != nil || reply.Data.Search == nil {
		return r, errCatalog
	}
	var ids []int64
	for _, raw := range reply.Data.Search.IDs {
		if id, err := raw.Int64(); err == nil && id > 0 && id <= 2147483647 && len(ids) < 8 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return r, nil
	}
	const byID = `query ($ids: [Int!], $first: Int!) {
		books(where: {id: {_in: $ids}}, limit: 8) { id title cached_image }
		editions(where: {book_id: {_eq: $first}}, order_by: {users_count: desc_nulls_last}, limit: 8) { id title cached_image }
	}`
	if err := request(byID, Params{"ids": ids, "first": ids[0]}); err != nil {
		return r, err
	}
	for _, id := range ids {
		for _, b := range reply.Data.Books {
			if int64(b.ID) == id {
				r.hardcoverImage(b)
			}
		}
	}
	for _, b := range reply.Data.Editions {
		r.hardcoverImage(b)
	}
	r.preferTitle(q.Title)
	return r, nil
}
