package main

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type coverKeys struct {
	Google         string `json:"google,omitempty"`
	Hardcover      string `json:"hardcover,omitempty"`
	ClearGoogle    bool   `json:"clear_google,omitempty"`
	ClearHardcover bool   `json:"clear_hardcover,omitempty"`
}

var catalogKey = regexp.MustCompile(`^[a-zA-Z0-9._~+/=-]+$`)

func (k *coverKeys) merge(old coverKeys) error {
	k.Google = strings.TrimSpace(k.Google)
	k.Hardcover = strings.TrimSpace(k.Hardcover)
	if strings.HasPrefix(strings.ToLower(k.Hardcover), "bearer ") {
		k.Hardcover = strings.TrimSpace(k.Hardcover[7:])
	}
	if k.Google == "" {
		k.Google = old.Google
	}
	if k.Hardcover == "" {
		k.Hardcover = old.Hardcover
	}
	if k.ClearGoogle {
		k.Google = ""
	}
	if k.ClearHardcover {
		k.Hardcover = ""
	}
	k.ClearGoogle, k.ClearHardcover = false, false
	if k.Google != "" && (len(k.Google) > 256 || !catalogKey.MatchString(k.Google)) {
		return errors.New("Проверьте ключ Google Books.")
	}
	if k.Hardcover != "" && (len(k.Hardcover) > 4096 || !catalogKey.MatchString(k.Hardcover)) {
		return errors.New("Проверьте токен Hardcover.")
	}
	return nil
}

var sourceNames = map[string]string{
	"all": "Все каталоги", "ol": "Open Library", "apple": "Apple Books",
	"wiki": "Wikidata", "google": "Google Books", "hardcover": "Hardcover",
}

func (k coverKeys) sources() []string {
	s := []string{"ol", "apple", "wiki"}
	if k.Google != "" {
		s = append(s, "google")
	}
	if k.Hardcover != "" {
		s = append(s, "hardcover")
	}
	return s
}

func (h coverHit) key() string {
	if h.Ref != "" {
		return h.Ref
	}
	return strconv.FormatInt(h.ID, 10)
}

func (h coverHit) source() string {
	if h.Ref == "" {
		return "ol"
	}
	source, _, _ := strings.Cut(h.Ref, ":")
	return source
}

var (
	appleHost = regexp.MustCompile(`^is[0-9]{1,2}(-ssl)?\.mzstatic\.com$`)
	volumeID  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	coverExt  = regexp.MustCompile(`(?i)\.(jpe?g|png|webp)$`)
)

// A reference is an ID, a Commons filename, or a CDN image path, never a
// caller-supplied URL. Revalidate stored drafts and LuCI input on every use.
func imageURL(ref string, large bool) string {
	if len(ref) == 0 || len(ref) > 768 || strings.ContainsAny(ref, "\\?#%\r\n\t\x00") || strings.Contains(ref, "..") {
		return ""
	}
	source, key, ok := strings.Cut(ref, ":")
	width := "300"
	if large {
		width = "1200"
	}
	if !ok {
		id, e := strconv.ParseInt(ref, 10, 64)
		if e != nil || id < 1 || id > 9999999999 || ref != strconv.FormatInt(id, 10) {
			return ""
		}
		if large {
			return coverURL(id, "L")
		}
		return coverURL(id, "M")
	}
	switch source {
	case "apple":
		host, path, _ := strings.Cut(key, "/")
		if appleHost.MatchString(host) && strings.HasPrefix(path, "image/thumb/") && !strings.HasSuffix(path, "/") {
			return (&url.URL{Scheme: "https", Host: host, Path: "/" + path + "/" + width + "x" + width + "bb.jpg"}).String()
		}
	case "google":
		if volumeID.MatchString(key) {
			return "https://books.google.com/books/content?id=" + key + "&printsec=frontcover&img=1&fife=w" + width
		}
	case "wiki":
		if !strings.ContainsAny(key, "/:") && coverExt.MatchString(key) {
			if large {
				width = "960"
			} else {
				width = "250"
			}
			return "https://commons.wikimedia.org/wiki/Special:FilePath/" + url.PathEscape(key) + "?width=" + width
		}
	case "hardcover":
		if !strings.HasPrefix(key, "/") && coverExt.MatchString(key) {
			return (&url.URL{Scheme: "https", Host: "images.hardcover.app", Path: "/" + key}).String()
		}
	}
	return ""
}

func (r *coverResults) candidate(ref, title, author string) {
	if len(r.Hits) >= searchLimit || imageURL(ref, false) == "" || slices.ContainsFunc(r.Hits, func(h coverHit) bool { return h.key() == ref }) {
		return
	}
	r.Hits = append(r.Hits, coverHit{Ref: ref, Title: fieldText(title, 130), Author: fieldText(author, 90)})
}

// Only metadata is fetched in parallel. Each source has its own slot so
// slow or failed responses never reorder or displace the other catalogues.
func (l *library) find(ctx context.Context, q coverQuery, source string, keys coverKeys) (coverResults, error) {
	q = q.clean()
	if q.label() == "" {
		return coverResults{}, errQuery
	}
	sources := keys.sources()
	if source != "" && source != "all" {
		if !slices.Contains(sources, source) {
			return coverResults{}, errors.New("Каталог не подключён. Проверьте настройки обложек в LuCI.")
		}
		if source == "wiki" && q.Title == "" {
			return coverResults{}, errors.New("Для поиска в Wikidata введите название книги.")
		}
		sources = []string{source}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	type part struct {
		hits   []coverHit
		failed bool
	}
	parts := make([]part, len(sources))
	var group sync.WaitGroup
	for i, src := range sources {
		if src == "wiki" && q.Title == "" {
			continue
		}
		group.Go(func() {
			var r coverResults
			var err error
			switch src {
			case "ol":
				r, err = l.search(ctx, q)
				if err == nil && r.Work != "" && len(r.Hits) < searchLimit {
					err = l.editions(ctx, &r)
				}
			case "apple":
				r, err = l.apple(ctx, q)
			case "wiki":
				r, err = l.wiki(ctx, q)
			case "google":
				r, err = l.google(ctx, q, keys.Google)
			case "hardcover":
				r, err = l.hardcover(ctx, q, keys.Hardcover)
			}
			parts[i] = part{r.Hits, err != nil && len(r.Hits) == 0}
		})
	}
	group.Wait()
	var result coverResults
	for i, p := range parts {
		if p.failed {
			result.Unavailable = append(result.Unavailable, sourceNames[sources[i]])
		}
	}
	// Round robin, including when Open Library alone has 18 editions.
	for n := 0; n < searchLimit; n++ {
		before := len(result.Hits)
		for _, p := range parts {
			if n < len(p.hits) && len(result.Hits) < searchLimit {
				result.Hits = append(result.Hits, p.hits[n])
			}
		}
		if len(result.Hits) == before || len(result.Hits) == searchLimit {
			break
		}
	}
	return result, nil
}
