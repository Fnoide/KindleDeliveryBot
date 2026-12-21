package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const mib = 1 << 20

type Config struct {
	Token   string            `json:"telegram_token"`
	Users   []int64           `json:"allowed_users"`
	Root    string            `json:"data_dir"`
	Local   string            `json:"local_api_dir"`
	Max     int64             `json:"max_local_mb"`
	Queue   int64             `json:"max_queue_mb"`
	Devices map[string]Device `json:"devices"`
	SMTP    *MailConfig       `json:"smtp"`
	Image   string            `json:"converter_image"`
	Memory  string            `json:"converter_memory"`
	Workers int               `json:"workers"`
	Nice    int               `json:"nice"`
	ToolDir string            `json:"tool_dir"`
	Timeout int               `json:"conversion_timeout_sec"`
}
type Device struct {
	Label   string            `json:"label"`
	Host    string            `json:"host"`
	User    string            `json:"user"`
	Key     string            `json:"key"`
	Port    int               `json:"port"`
	Known   string            `json:"known_hosts"`
	Folders map[string]Folder `json:"folders"`
}
type Folder struct {
	Path   string `json:"path"`
	Reader string `json:"reader"`
}
type MailConfig struct {
	Host     string   `json:"host"`
	Security string   `json:"security"`
	User     string   `json:"user"`
	Password string   `json:"password"`
	Sender   string   `json:"sender"`
	Port     int      `json:"port"`
	Accounts []string `json:"accounts"`
	Limit    int64    `json:"max_attachment_mb"`
}
type Dest struct {
	Folder
	Device string `json:"device,omitempty"`
	Label  string `json:"label"`
	Email  string `json:"email,omitempty"`
}
type Choice struct {
	Device string `json:"device,omitempty"`
	Folder string `json:"folder,omitempty"`
	Email  string `json:"email,omitempty"`
	Mode   string `json:"mode,omitempty"`
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,20}$`)
var kindleAddress = regexp.MustCompile(`(?i)^[a-z0-9._+-]{1,88}@kindle\.com$`)
var hostPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)

func parseConfig(data []byte) (Config, error) {
	c := Config{Workers: 1, Nice: 12, Timeout: 1200, Memory: "768m", ToolDir: "/opt/kindlebot/bin"}
	err := json.Unmarshal(bytes.TrimPrefix(data, []byte{239, 187, 191}), &c)
	return c, err
}

func loadConfig(file string) (Config, error) {
	return readConfig(file, false)
}

func readConfig(file string, saving bool) (Config, error) {
	data, e := os.ReadFile(file)
	if e != nil {
		return Config{}, e
	}
	c, e := parseConfig(data)
	if e != nil {
		return c, e
	}
	if !regexp.MustCompile(`^[0-9]+:[\w-]+$`).MatchString(c.Token) || strings.Contains(c.Token, "REPLACE_ME") || len(c.Users) == 0 {
		return c, errors.New("укажите telegram_token и allowed_users")
	}
	for _, id := range c.Users {
		if id <= 0 {
			return c, errors.New("нужен числовой Telegram ID")
		}
	}
	if c.Local != "" && !existingDir(c.Local) {
		return c, fmt.Errorf("Telegram → Каталог локального API: папка %q недоступна. Для обычного Telegram оставьте поле пустым", c.Local)
	}
	if c.Workers < 1 || c.Workers > 4 || c.Nice < 0 || c.Nice > 19 || c.Timeout < 10 || c.Timeout > 86400 || c.Max < 1 || c.Max > 4096 || c.Queue < 1 || c.Queue > 1048576 || !filepath.IsAbs(c.ToolDir) {
		return c, errors.New("проверьте лимиты и tool_dir")
	}
	if c.Image != "" && (!regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@-]*$`).MatchString(c.Image) || !regexp.MustCompile(`^[1-9][0-9]*[kmgtKMGT]?$`).MatchString(c.Memory)) {
		return c, errors.New("проверьте имя образа и лимит памяти Calibre")
	}
	if len(c.Devices) == 0 && c.SMTP == nil {
		return c, errors.New("нет получателей")
	}
	for key, d := range c.Devices {
		if !idPattern.MatchString(key) || !idPattern.MatchString(d.User) || !hostPattern.MatchString(d.Host) || d.Port < 1 || d.Port > 65535 || d.Label == "" || len(d.Folders) == 0 {
			return c, fmt.Errorf("Kindle %s: проверьте ID, название, адрес, порт, пользователя и папки", key)
		}
		for _, p := range []string{d.Key, d.Known} {
			st, e := os.Stat(p)
			if !filepath.IsAbs(p) || strings.ContainsAny(p, "\r\n\x00") {
				return c, fmt.Errorf("Kindle %s: укажите абсолютный путь к файлу SSH", key)
			}
			if saving && os.IsNotExist(e) {
				continue
			}
			if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				return c, fmt.Errorf("Kindle %s: недоступен файл %s. В разделе «Kindle по Wi-Fi» подготовьте ключ и нажмите «Подключить Kindle»", key, p)
			}
		}
		for k, f := range d.Folders {
			if !idPattern.MatchString(k) || !validFolder(f) {
				return c, fmt.Errorf("Kindle %s: проверьте ID и путь папки %s. Нужен путь внутри /mnt/us/ без завершающего слеша", key, k)
			}
		}
	}
	if m := c.SMTP; m != nil {
		if !hostPattern.MatchString(m.Host) || m.Port < 1 || m.Port > 65535 || m.Limit < 1 || m.User == "" || m.Password == "" || m.Password == "REPLACE_ME" || !regexp.MustCompile(`^[a-zA-Z0-9._+-]+@[a-zA-Z0-9.-]+$`).MatchString(m.Sender) || (m.Security != "ssl" && m.Security != "starttls") {
			return c, errors.New("заполните SMTP или задайте smtp = null")
		}
		for _, a := range m.Accounts {
			if !kindleAddress.MatchString(a) {
				return c, errors.New("неверный адрес Kindle")
			}
		}
	}
	if err := checkDataDir(c.Root, saving); err != nil {
		return c, err
	}
	return c, nil
}
func validFolder(f Folder) bool {
	return (f.Reader == "stock" || f.Reader == "ko") && strings.HasPrefix(f.Path, "/mnt/us/") && path.Clean(f.Path) == f.Path && strings.IndexFunc(f.Path, unicode.IsControl) < 0
}
func (c Config) dest(x Choice) (Dest, error) {
	if x.Email != "" && c.SMTP != nil && kindleAddress.MatchString(x.Email) {
		return Dest{Email: x.Email, Label: x.Email, Folder: Folder{Reader: "amazon"}}, nil
	}
	d, ok := c.Devices[x.Device]
	f, exists := d.Folders[x.Folder]
	if !ok || !exists {
		return Dest{}, errors.New("маршрут недоступен, выберите /start")
	}
	return Dest{Device: x.Device, Label: d.Label + " → " + f.Path, Folder: f}, nil
}

var modes = map[string]string{"auto": "Авто", "keep": "Без конвертации", "azw3": "AZW3", "epub": "EPUB", "manga": "Манга ↤"}

func in(ext, list string) bool { return ext != "" && strings.Contains(" "+list+" ", " "+ext+" ") }

const comics = "cbz cbr cb7"
const amazon = "epub pdf docx txt rtf html htm doc"
const stock = "azw azw3 mobi kfx pdf txt"
const ko = "epub pdf txt djvu fb2 fb2.zip fbz mobi cbz rtf doc html htm"

func extension(s string) string {
	s = strings.ToLower(s)
	if strings.HasSuffix(s, ".fb2.zip") {
		return "fb2.zip"
	}
	return strings.TrimPrefix(path.Ext(s), ".")
}
func cleanName(name string) (string, error) {
	ext := extension(name)
	if !in(ext, comics+" "+amazon+" "+stock+" "+ko+" odt lit prc pdb htmlz txtz") || len(name) <= len(ext)+1 {
		return "", errors.New("неподдерживаемый формат книги")
	}
	stem := strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) || strings.ContainsRune("\\/:*?\"<>|", c) {
			return '_'
		}
		return c
	}, name[:len(name)-1-len(ext)])
	stem = strings.Trim(stem, " .-")
	if len(stem) > 150 {
		stem = stem[:150]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
	}
	if stem == "" {
		stem = "Book"
	}
	return stem + "." + ext, nil
}
func plan(name, reader, mode string) (string, error) {
	ext := extension(name)
	if modes[mode] == "" {
		return "", errors.New("выберите режим через /start")
	}
	if mode == "keep" {
		if reader == "amazon" && !in(ext, amazon) {
			return "", errors.New("этот формат нельзя отправить в Amazon без конвертации")
		}
		return name, nil
	}
	if mode == "manga" && !in(ext, comics) {
		return "", errors.New("режим манги принимает CBZ, CBR или CB7")
	}
	target := mode
	if mode == "auto" || mode == "manga" {
		if mode == "auto" && in(ext, map[string]string{"ko": ko, "stock": stock, "amazon": amazon}[reader]) {
			return name, nil
		}
		target = "epub"
		if reader == "stock" {
			target = "azw3"
		}
		if in(ext, comics) {
			if reader == "stock" {
				target = "pdf"
			}
			if reader == "ko" && mode == "auto" {
				target = "cbz"
			}
		}
	}
	if reader == "amazon" && target == "azw3" {
		return "", errors.New("Amazon требует EPUB")
	}
	return name[:len(name)-len(ext)] + target, nil
}
