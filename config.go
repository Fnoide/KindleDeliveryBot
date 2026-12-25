package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const mib = 1 << 20

type Config struct {
	CoverKeys  coverKeys       `json:"cover_keys,omitzero"`
	Family     FamilyConfig    `json:"family"`
	Token      string          `json:"telegram_token"`
	Users      []int64         `json:"allowed_users"`
	Root       string          `json:"data_dir"`
	Local      string          `json:"local_api_dir"`
	Max        int64           `json:"max_local_mb"`
	Queue      int64           `json:"max_queue_mb"`
	Targets    map[string]Dest `json:"targets"`
	accountDir string
	Image      string `json:"converter_image"`
	Memory     string `json:"converter_memory"`
	Workers    int    `json:"workers"`
	Nice       int    `json:"nice"`
	ToolDir    string `json:"tool_dir"`
	Timeout    int    `json:"conversion_timeout_sec"`
}
type Dest struct {
	Account string `json:"account"`
	Serial  string `json:"serial"`
	Label   string `json:"label"`
}
type Choice struct {
	Target string `json:"target"`
	Mode   string `json:"mode,omitempty"`
}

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
	c.accountDir = filepath.Join(filepath.Dir(file), "amazon")
	if len(c.Targets) == 0 && !saving {
		return c, errors.New("Подключите Amazon и выберите Kindle в LuCI")
	}
	for id, d := range c.Targets {
		if !accountID.MatchString(d.Account) || id != targetID(d.Account, d.Serial) || d.Serial == "" || strings.TrimSpace(d.Label) == "" || len([]rune(d.Label)) > 60 || strings.IndexFunc(d.Label, unicode.IsControl) >= 0 {
			return c, errors.New("проверьте название и выбор Kindle")
		}
		if _, err := loadAccount(c.accountDir, d.Account); err != nil {
			return c, err
		}
	}
	if err := c.validateFamily(); err != nil {
		return c, err
	}
	if err := checkDataDir(c.Root, saving); err != nil {
		return c, err
	}
	return c, nil
}
func (c Config) dest(x Choice) (Dest, error) {
	d, ok := c.Targets[x.Target]
	if !ok || x.Target == "" {
		return Dest{}, errors.New("Выберите привязанный Kindle через /start")
	}
	return d, nil
}

func in(ext, list string) bool { return ext != "" && strings.Contains(" "+list+" ", " "+ext+" ") }

const comics = "cbz cbr cb7"
const amazon = "epub pdf docx txt rtf html htm doc"
const convertible = "azw3 mobi kfx fb2 fb2.zip fbz odt lit prc pdb htmlz txtz djvu"

func extension(s string) string {
	s = strings.ToLower(s)
	if strings.HasSuffix(s, ".fb2.zip") {
		return "fb2.zip"
	}
	return strings.TrimPrefix(filepath.Ext(s), ".")
}
func cleanName(name string) (string, error) {
	ext := extension(name)
	if !in(ext, comics+" "+amazon+" "+convertible) || len(name) <= len(ext)+1 {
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
func plan(name, mode string) (string, error) {
	ext := extension(name)
	if l, ok := parseLayout(mode); ok {
		if !in(ext, comics+" mobi epub") && !(ext == "pdf" && l.format == "pdf") {
			return "", errLayout
		}
		return name[:len(name)-len(ext)] + l.format, nil
	}
	switch mode {
	case "cover":
		if !in(ext, "epub pdf") {
			return "", errLayout
		}
		return name, nil
	case "auto", "keep", "epub", "comic", "manga", "mangaepub":
	default:
		return "", errors.New("Выберите формат для загруженного файла")
	}
	if mode == "keep" && !in(ext, amazon) {
		return "", errors.New("Send to Kindle не принимает этот файл напрямую. Выберите формат для преобразования")
	}
	if (mode == "auto" || mode == "keep") && in(ext, amazon) {
		return name, nil
	}
	if (mode == "comic" || mode == "manga" || mode == "mangaepub") && !in(ext, comics) {
		if in(ext, "epub pdf") {
			return name, nil
		}
		return "", errors.New("Для этого файла выберите тип издания и параметры разворотов заново")
	}
	target := "epub"
	if in(ext, comics) && mode != "epub" && mode != "mangaepub" {
		target = "pdf"
	}
	return name[:len(name)-len(ext)] + target, nil
}
