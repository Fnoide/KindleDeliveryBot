package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html/charset"
)

type coverQuery struct {
	Title  string `json:"title"`
	Author string `json:"author"`
	ISBN   string `json:"isbn,omitempty"`
}

var isbnPattern = regexp.MustCompile(`^(?:[0-9]{9}[0-9X]|97[89][0-9]{10})$`)

func isbnNumber(v string) string {
	v = strings.TrimSpace(strings.ToUpper(v))
	v = strings.TrimPrefix(v, "URN:ISBN:")
	v = strings.NewReplacer("-", "", " ", "").Replace(v)
	if isbnPattern.MatchString(v) {
		return v
	}
	return ""
}

func (q coverQuery) clean() coverQuery {
	return coverQuery{fieldText(q.Title, 150), fieldText(q.Author, 100), isbnNumber(q.ISBN)}
}

func parseQuery(s string) coverQuery {
	if n := isbnNumber(s); n != "" {
		return coverQuery{ISBN: n}
	}
	title, author, _ := strings.Cut(s, "|")
	return coverQuery{Title: title, Author: author}.clean()
}
func (q coverQuery) label() string {
	if q.Title == "" {
		return q.ISBN
	}
	if q.Author == "" {
		return q.Title
	}
	return q.Title + " · " + q.Author
}

// Only read description metadata. In particular don't decode embedded FB2
// images, or send an entire book to a lookup service.
func fbQuery(r io.Reader) coverQuery {
	d := xml.NewDecoder(io.LimitReader(r, 2*mib))
	d.CharsetReader = charset.NewReaderLabel
	var q coverQuery
	for {
		tok, e := d.Token()
		if e != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "body", "binary":
			return q.clean()
		case "description":
			var desc struct {
				Title   string `xml:"title-info>book-title"`
				Authors []struct {
					First string `xml:"first-name"`
					Last  string `xml:"last-name"`
					Nick  string `xml:"nickname"`
				} `xml:"title-info>author"`
				ISBN string `xml:"publish-info>isbn"`
			}
			if d.DecodeElement(&desc, &start) != nil {
				return q
			}
			q.Title, q.ISBN = desc.Title, desc.ISBN
			if len(desc.Authors) > 0 {
				a := desc.Authors[0]
				q.Author = strings.TrimSpace(a.First + " " + a.Last)
				if q.Author == "" {
					q.Author = a.Nick
				}
			}
			return q.clean()
		}
	}
	return q
}

func suggestQuery(file, name string) coverQuery {
	q := coverQuery{}
	f, err := os.Open(file)
	if err == nil {
		defer f.Close()
		switch extension(name) {
		case "fb2":
			q = fbQuery(f)
		case "fbz", "fb2.zip":
			if st, e := f.Stat(); e == nil {
				if z, e := zip.NewReader(f, st.Size()); e == nil {
					for _, it := range z.File {
						if extension(it.Name) == "fb2" {
							if src, e := it.Open(); e == nil {
								q = fbQuery(src)
								src.Close()
							}
							break
						}
					}
				}
			}
		case "epub":
			if st, e := f.Stat(); e == nil {
				if pkg, ok := readMetadata(f, st.Size()); ok {
					for _, v := range pkg.Title {
						if strings.TrimSpace(v) != "" {
							q.Title = v
							break
						}
					}
					if len(pkg.Authors) > 0 {
						q.Author = pkg.Authors[0]
					}
					for _, v := range pkg.Identifiers {
						if n := isbnNumber(v); n != "" {
							q.ISBN = n
							break
						}
					}
				}
			}
		}
	}
	q = q.clean()
	if q.Title == "" && q.ISBN == "" {
		base := name
		if n := len(name) - 1 - len(extension(name)); n > 0 {
			base = name[:n]
		}
		base = strings.TrimSpace(strings.ReplaceAll(base, "_", " "))
		if n := isbnNumber(base); n != "" {
			q.ISBN = n
		} else if strings.Trim(base, "0123456789 -") != "" {
			q.Title = base
		}
	}
	return q.clean()
}

type coverHit struct {
	// ID is retained for Open Library and drafts saved before v3.6.2.
	ID     int64  `json:"id,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Thumb  string `json:"thumb,omitempty"` // only populated for LuCI
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
}
type coverResults struct {
	Hits        []coverHit `json:"hits"`
	Unavailable []string   `json:"unavailable,omitempty"`
	Work        string     `json:"work,omitempty"`
	Title       string     `json:"title,omitempty"`
	Author      string     `json:"author,omitempty"`
}

const searchLimit = 18

var workPattern = regexp.MustCompile(`^/works/OL[0-9]{1,14}W$`)
var errCatalog = errors.New("Каталог сейчас недоступен. Повторите поиск позже или загрузите свою обложку.")
var errImage = errors.New("Не удалось загрузить эту обложку. Выберите другую или прикрепите свою.")
var errQuery = errors.New("Укажите название книги или ISBN.")

// Never redirect authenticated metadata requests. Images may be served by
// another host, but only within the original catalogue's known CDN.
func catalogRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) == 0 || len(via) > 4 || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return http.ErrUseLastResponse
	}
	from, to := via[0].URL.Host, u.Host
	switch from {
	case "openlibrary.org", "covers.openlibrary.org":
		if to == from || to == "archive.org" || strings.HasSuffix(to, ".archive.org") {
			return nil
		}
	case "commons.wikimedia.org":
		if to == from || to == "upload.wikimedia.org" {
			return nil
		}
	case "books.google.com":
		if to == from || to == "books.googleusercontent.com" {
			return nil
		}
	default:
		if (appleHost.MatchString(from) && appleHost.MatchString(to)) || (from == "images.hardcover.app" && to == from) {
			return nil
		}
	}
	return http.ErrUseLastResponse
}

type library struct {
	client *http.Client
	mu     sync.Mutex
	next   time.Time
}

var catalog = &library{client: &http.Client{Timeout: 7 * time.Second, CheckRedirect: catalogRedirect}}

func (l *library) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	// Space out metadata requests in the persistent bot process.
	if strings.HasPrefix(address, "https://openlibrary.org/") {
		l.mu.Lock()
		when := l.next
		if time.Now().Before(when) {
			select {
			case <-ctx.Done():
				l.mu.Unlock()
				return nil, errCatalog
			case <-time.After(time.Until(when)):
			}
		}
		l.next = time.Now().Add(time.Second)
		l.mu.Unlock()
	}
	req, e := http.NewRequestWithContext(ctx, "GET", address, nil)
	if e != nil {
		return nil, errCatalog
	}
	return l.read(req, limit)
}

func (l *library) read(req *http.Request, limit int64) ([]byte, error) {
	req.Header.Set("User-Agent", "KindleDeliveryBot (https://github.com/Fnoide/KindleDeliveryBot)")
	resp, e := l.client.Do(req)
	if e != nil {
		return nil, errCatalog
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > limit {
		return nil, errCatalog
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || int64(len(raw)) > limit {
		return nil, errCatalog
	}
	return raw, nil
}
func (r *coverResults) add(id int64, title, author string) {
	if id <= 0 || id > 9999999999 || len(r.Hits) >= searchLimit || slices.ContainsFunc(r.Hits, func(h coverHit) bool { return h.ID == id }) {
		return
	}
	r.Hits = append(r.Hits, coverHit{ID: id, Title: fieldText(title, 130), Author: fieldText(author, 90)})
}
func (l *library) search(ctx context.Context, q coverQuery) (coverResults, error) {
	q = q.clean()
	var res coverResults
	params := url.Values{"lang": {"ru"}, "limit": {"10"}, "fields": {"key,title,author_name,cover_i,editions,editions.cover_i,editions.title"}}
	if q.Title != "" {
		params.Set("title", q.Title)
		if q.Author != "" {
			params.Set("author", q.Author)
		}
	} else if q.ISBN != "" {
		params.Set("isbn", q.ISBN)
	} else {
		return res, errQuery
	}
	data, err := l.get(ctx, "https://openlibrary.org/search.json?"+params.Encode(), mib)
	if err != nil {
		return res, err
	}
	type item struct {
		Key      string
		Title    string
		Authors  []string `json:"author_name"`
		ID       int64    `json:"cover_i"`
		Editions struct {
			NumFound int
			Docs     []struct {
				Title string
				ID    int64 `json:"cover_i"`
			}
		}
	}
	var reply struct{ Docs []item }
	if json.Unmarshal(data, &reply) != nil {
		return res, errCatalog
	}
	exact := slices.ContainsFunc(reply.Docs, func(it item) bool { return strings.EqualFold(strings.TrimSpace(it.Title), q.Title) })
	best := -1
	for _, it := range reply.Docs {
		if exact && !strings.EqualFold(strings.TrimSpace(it.Title), q.Title) {
			continue
		}
		author := ""
		if len(it.Authors) > 0 {
			author = it.Authors[0]
		}
		for _, ed := range it.Editions.Docs {
			res.add(ed.ID, ed.Title, author)
		}
		res.add(it.ID, it.Title, author)
		if workPattern.MatchString(it.Key) && it.Editions.NumFound > best {
			best = it.Editions.NumFound
			res.Work, res.Title, res.Author = it.Key, fieldText(it.Title, 130), fieldText(author, 90)
		}
		if !exact && len(res.Hits) > 0 {
			break
		}
	}
	return res, nil
}
func (l *library) editions(ctx context.Context, res *coverResults) error {
	if !workPattern.MatchString(res.Work) {
		return errCatalog
	}
	data, e := l.get(ctx, "https://openlibrary.org"+res.Work+".json", mib)
	var work struct{ Covers []int64 }
	if e != nil || json.Unmarshal(data, &work) != nil {
		return errCatalog
	}
	for _, id := range work.Covers {
		res.add(id, res.Title, res.Author)
	}
	res.Work = ""
	return nil
}
func coverURL(id int64, size string) string {
	return fmt.Sprintf("https://covers.openlibrary.org/b/id/%d-%s.jpg?default=false", id, size)
}
func (l *library) download(ctx context.Context, ref string) ([]byte, error) {
	address := imageURL(ref, true)
	if address == "" {
		return nil, errImage
	}
	b, e := l.get(ctx, address, maxCover)
	if e != nil {
		return nil, errImage
	}
	img, e := normalizeCover(b)
	if e != nil {
		return nil, errImage
	}
	return img, nil
}
