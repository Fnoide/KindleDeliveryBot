package main

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Fnoide/KindleDeliveryBot/internal/mtwire"
)

// Manual mode holds forwarded entries. Shared mode accepts commands only
// from the pinned personal bot's results or their local cache.
type zSession struct {
	Shared    bool        `json:"shared,omitempty"`
	Scope     string      `json:"scope,omitempty"`
	Page      mtwire.Page `json:"page,omitempty"`
	Busy      string      `json:"busy,omitempty"`
	Selected  int         `json:"selected,omitempty"`
	Keys      []string    `json:"keys,omitempty"`
	Candidate string      `json:"candidate,omitempty"`
	Query     string      `json:"query,omitempty"`
	Format    string      `json:"format,omitempty"`
	Russian   bool        `json:"russian,omitempty"`
	Books     []zBook     `json:"books,omitempty"`
}

func forwardedBook(m Message) bool {
	if m.Document == nil || zSender(m) == "" {
		return false
	}
	_, err := cleanName(m.Document.Name)
	return err == nil
}

type zBook struct{ Title, Author, Details, Command string }

var botNamePattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9_]{1,28}bot$`)
var bookLine = regexp.MustCompile(`^(/book_[a-zA-Z0-9_-]{1,80})(?:\s|$)`)
var bookSuffix = regexp.MustCompile(`(?i)[ _,(\[]+z[_-]library[_ .-][a-z]{2,6}(?:[, _]+1lib[_ .-][a-z]{2,6})?(?:[, _]+z[_-]lib[_ .-][a-z]{2,6})?[)\]]?$`)

func tidyBookName(name string) string {
	ext := extension(name)
	if ext == "" || len(name) <= len(ext)+1 {
		return name
	}
	base := name[:len(name)-len(ext)-1]
	if cleaned := bookSuffix.ReplaceAllString(base, ""); cleaned != "" && cleaned != base {
		return strings.TrimSpace(strings.ReplaceAll(cleaned, "_", " ")) + "." + ext
	}
	return name
}
func zName(s string) string {
	name := strings.TrimPrefix(strings.TrimSpace(s), "@")
	if !botNamePattern.MatchString(name) {
		return ""
	}
	return name
}
func zSender(m Message) string {
	if m.Origin != nil && m.Origin.Type == "user" && m.Origin.Sender.IsBot {
		return zName(m.Origin.Sender.Username)
	}
	return ""
}
func zForward(m Message) bool {
	sender := zSender(m)
	return sender != "" && strings.Contains(m.Text, "/book_")
}
func zURL(name, query string) string {
	link := "link:https://t.me/" + zName(name)
	if query != "" {
		link += "?text=" + strings.ReplaceAll(url.QueryEscape(query), "+", "%20")
	}
	return link
}
func zResults(input string) []zBook {
	var books []zBook
	var lines []string
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "📚") {
			lines = nil
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "📚"), "\ufe0f"))
			if line == "" {
				continue
			}
		}
		if m := bookLine.FindStringSubmatch(line); m != nil {
			if len(lines) > 0 {
				book := zBook{Title: fieldText(lines[0], 76), Command: m[1]}
				if len(lines) > 1 {
					book.Author = fieldText(lines[1], 65)
				}
				info := []string{}
				if len(lines) > 2 {
					info = append(info, lines[2:]...)
				}
				info = append(info, strings.Trim(strings.TrimPrefix(line, m[1]), " ()↗️"))
				book.Details = fieldText(strings.Join(info, " · "), 90)
				books = append(books, book)
				if len(books) >= 10 {
					break
				}
			}
			lines = nil
			continue
		}
		lines = append(lines, line)
		if len(lines) > 5 {
			lines = lines[1:]
		}
	}
	return books
}
func (c *chat) zOpen(input string) (string, Rows, error) {
	c.reset()
	c.p.Z = &zSession{}
	if input != "" {
		return c.zInput(Message{Text: input})
	}
	return c.zPage("")
}
func (c *chat) zInput(m Message) (string, Rows, error) {
	if c.p.Z == nil {
		c.reset()
		c.p.Z = &zSession{}
	}
	z := c.p.Z
	raw := strings.TrimSpace(m.Text)
	sender := zSender(m)
	if m.Origin != nil && sender == "" {
		return c.zPage("Перешлите сообщение напрямую от бота или укажите его @имя.")
	}
	if sender == "" && strings.HasPrefix(raw, "@") {
		sender = zName(raw)
		if sender == "" {
			return c.zPage("Проверьте @имя бота. Оно должно заканчиваться на bot.")
		}
	}
	if sender != "" && !strings.EqualFold(sender, c.p.ZName) {
		*z = zSession{Candidate: sender, Books: zResults(raw)}
		return c.zPage("")
	}
	if zName(c.p.ZName) == "" {
		return c.zPage("Нужно только @имя вашего персонального бота. Токен не присылайте.")
	}
	if books := zResults(raw); len(books) > 0 {
		z.Books = books
		z.Candidate = ""
		return c.zPage("")
	}
	if sender != "" || strings.Contains(raw, "/book_") {
		return c.zPage("Список изданий не распознан. Можно выбрать книгу в личном боте и переслать сюда сам файл.")
	}
	if strings.ContainsAny(raw, "\r\n") || len([]rune(raw)) > 190 || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return c.zPage("Пришлите короткий запрос одной строкой. Не присылайте пароли или токены.")
	}
	z.Query = fieldText(raw, 190)
	z.Books = nil
	z.Candidate = ""
	return c.zPage("")
}
func (c *chat) zAction(op string) (string, Rows, error) {
	z := c.p.Z
	switch op {
	case "connect":
		if zName(z.Candidate) == "" {
			return "", nil, stale
		}
		c.p.ZName = z.Candidate
		z.Candidate = ""
	case "unlink":
		c.p.ZName = ""
		*z = zSession{}
	case "new":
		*z = zSession{}
	case "language":
		z.Russian = !z.Russian
	case "any", "epub", "fb2", "pdf", "mobi":
		z.Format = op
		if op == "any" {
			z.Format = ""
		}
	case "list":
		return c.zPage("")
	default:
		idx, e := strconv.Atoi(op)
		if e != nil || idx < 0 || idx >= len(z.Books) || zName(c.p.ZName) == "" {
			return "", nil, stale
		}
		item := z.Books[idx]
		c.p.Nonce = nonce()
		var rows Rows
		rows.add("Открыть команду в @"+c.p.ZName+" ↗", zURL(c.p.ZName, item.Command))
		rows.add("Скопировать команду", "copy:"+item.Command)
		rows.add("← Издания", "z:"+c.p.Nonce+":list")
		return item.Title + "\n" + item.Author + "\n" + item.Details + "\n\nОтправьте команду в личном боте и перешлите полученный документ сюда. Если поле ввода пустое, скопируйте команду кнопкой ниже.", append(rows, home), nil
	}
	return c.zPage("")
}
func (c *chat) zPage(note string) (string, Rows, error) {
	z := c.p.Z
	c.p.Nonce = nonce()
	key := "z:" + c.p.Nonce + ":"
	var rows Rows
	heading := "📚 Z-Library"
	if note != "" {
		heading += "\n\n" + note
	}
	if z.Candidate != "" {
		rows.add("Подключить @"+z.Candidate, key+"connect")
		return heading + "\n\nЭто ваш персональный бот @" + z.Candidate + "? Проверьте имя перед привязкой. К нему будут вести кнопки поиска.", append(rows, home), nil
	}
	if zName(c.p.ZName) == "" {
		return heading + "\n\nПерешлите сюда список результатов из своего персонального бота Z-Library или пришлите его @имя. Токен и пароль не нужны.\n\nУже есть книга? Просто перешлите документ.", Rows{home}, nil
	}
	heading += "\n@" + c.p.ZName
	if len(z.Books) > 0 {
		heading += "\n\nВыберите издание из пересланного списка."
		for i, b := range z.Books {
			heading += fmt.Sprintf("\n\n%d. %s · %s\n%s", i+1, b.Title, b.Author, b.Details)
			rows.add(fmt.Sprintf("%d · %s", i+1, fieldText(b.Title+" "+b.Details, 48)), key+strconv.Itoa(i))
		}
		rows.add("Новый поиск", key+"new")
	} else {
		if z.Query == "" {
			heading += "\n\nПришлите название, автора или ISBN. Можно сразу указать язык и формат.\n\nЕсли вы уже нашли книгу, перешлите список изданий или сам документ."
			rows.add("Открыть личного бота ↗", zURL(c.p.ZName, ""))
		} else {
			query := z.Query
			if z.Russian {
				query += " russian"
			}
			if z.Format != "" {
				query += " " + z.Format
			}
			heading += "\n\n" + query + "\n\nОткройте личного бота и отправьте запрос. Если Telegram не подставил текст, скопируйте его кнопкой. Перешлите сюда файл или список результатов."
			rows.add("Открыть запрос в Z-Library ↗", zURL(c.p.ZName, query))
			rows.add("Скопировать запрос", "copy:"+query)
			lang := "Язык · любой"
			if z.Russian {
				lang = "Язык · русский"
			}
			rows.add(lang, key+"language")
			var formats []Button
			for _, f := range []string{"any", "epub", "fb2", "pdf", "mobi"} {
				label := strings.ToUpper(f)
				if f == "any" {
					label = "Все"
				}
				if z.Format == f || f == "any" && z.Format == "" {
					label = "✓ " + label
				}
				formats = append(formats, Button{label, key + f})
			}
			rows = append(rows, formats)
			rows.add("Новый поиск", key+"new")
		}
	}
	rows.add("Отвязать от KindleDeliveryBot", key+"unlink")
	return heading, append(rows, home), nil
}
