package main

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/Fnoide/KindleDeliveryBot/internal/stk"
)

// Read only the package metadata, never a full book or its images. ReaderAt
// leaves the stream at offset zero for the subsequent signed upload.
func metadata(f io.ReaderAt, size int64, name string) (string, string) {
	title := fieldText(strings.TrimSuffix(name, filepath.Ext(name)), 100)
	author := "Без автора"
	if extension(name) != "epub" {
		return title, author
	}
	pkg, ok := readMetadata(f, size)
	if !ok {
		return title, author
	}
	for _, v := range pkg.Title {
		if t := fieldText(v, 100); t != "" {
			title = t
			break
		}
	}
	if a := fieldText(strings.Join(pkg.Authors, ", "), 60); a != "" {
		author = a
	}
	return title, author
}

type packageMetadata struct {
	Title       []string `xml:"metadata>title"`
	Authors     []string `xml:"metadata>creator"`
	Identifiers []string `xml:"metadata>identifier"`
}

func readMetadata(f io.ReaderAt, size int64) (packageMetadata, bool) {
	var pkg packageMetadata
	z, err := zip.NewReader(f, size)
	if err != nil {
		return pkg, false
	}
	decode := func(entry string, n int64, dst any) bool {
		file, e := z.Open(entry)
		if e != nil {
			return false
		}
		defer file.Close()
		return xml.NewDecoder(io.LimitReader(file, n)).Decode(dst) == nil
	}
	var container struct {
		Files []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if !decode("META-INF/container.xml", 64<<10, &container) || len(container.Files) == 0 ||
		!decode(container.Files[0].Path, 2<<20, &pkg) {
		return pkg, false
	}
	return pkg, true
}

func fieldText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	for _, c := range s {
		if maxRunes == 0 {
			break
		}
		if unicode.IsPrint(c) {
			b.WriteRune(c)
			maxRunes--
		}
	}
	return b.String()
}

// The response can include account details or a signed URL. Only emit our
// own stage names and hints, never Amazon's raw message or request path.
func amazonFailure(api *stk.APIError) error {
	stage, hint := "загрузка файла", "Проверьте время NanoPi и соединение. Повторите из очереди."
	switch api.Path {
	case "/import/upload-url":
		stage, hint = "запрос ссылки", "Файл ещё не передан. Проверьте подключение Amazon в LuCI."
	case "/import/kindle-doc/send-to-kindle":
		stage, hint = "подтверждение доставки", "Проверьте библиотеку и выбранный Kindle перед повтором."
		body := strings.ToLower(api.Body)
		switch {
		case strings.Contains(body, "targetdevice") || strings.Contains(body, "invaliddevice"):
			hint = "Обновите список устройств в LuCI и выберите Kindle заново."
		case strings.Contains(body, "inputformat") || strings.Contains(body, "unsupportedformat"):
			hint = "Amazon отклонил формат книги. Проверьте исходник и выберите другой доступный формат."
		case strings.Contains(body, "author") || strings.Contains(body, "title"):
			hint = "Проверьте название и автора в метаданных книги."
		}
	}
	if api.Status == 200 {
		return fmt.Errorf("Amazon · %s. Сервис не подтвердил операцию. %s", stage, hint)
	}
	return fmt.Errorf("Amazon · %s · HTTP %d. %s", stage, api.Status, hint)
}
