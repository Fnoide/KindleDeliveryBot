package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// rpcd invokes the plugin once per call. Configuration passes via stdin only.
// No credentials are returned to LuCI, even to administrators.
type setupRequest struct {
	Group     int64      `json:"group"`
	Password  string     `json:"password"`
	BotName   string     `json:"bot_name"`
	CoverID   int64      `json:"cover_id"`
	CoverRef  string     `json:"cover_ref"`
	Source    string     `json:"source"`
	Query     coverQuery `json:"query"`
	Work      string     `json:"work"`
	CoverSize int64      `json:"cover_size"`
	Spread    string     `json:"spread"`
	Direction string     `json:"direction"`
	Kind      string     `json:"kind"`
	Login     apiLogin   `json:"login"`
	Revision  string     `json:"revision"`
	ID        string     `json:"id"`
	URL       string     `json:"url"`
	Name      string     `json:"name"`
	Size      int64      `json:"size"`
	Choice    Choice     `json:"choice"`
}
type rpcRequest struct {
	Settings string `json:"settings"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
}

func revision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func configured(s string) bool    { return s != "" && !strings.Contains(s, "REPLACE_ME") }

func httpsPort(list string) int {
	for _, listen := range strings.Fields(list) {
		value := listen[strings.LastIndex(listen, ":")+1:]
		if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
			return port
		}
	}
	return 443
}

func publicSettings(file string) (Params, error) {
	data, e := os.ReadFile(file)
	if e != nil {
		return nil, errors.New("не удалось прочитать config.json")
	}
	c, e := parseConfig(data)
	if e != nil {
		return nil, errors.New("исправьте синтаксис config.json по SSH")
	}
	result := Params{"revision": revision(data), "has_token": configured(c.Token), "accounts": accounts(filepath.Join(filepath.Dir(file), "amazon"))}
	options := storageOptions()
	result["storage"] = options
	result["suggested"] = suggestDataDir(c, options)
	c.Token = ""
	result["cover_sources"] = c.CoverKeys.sources()
	c.CoverKeys = coverKeys{}
	// Wrapping JSON as a string avoids ubus converting empty arrays and large IDs.
	settings, e := json.Marshal(c)
	if e != nil {
		return nil, e
	}
	result["settings"] = string(settings)
	return result, nil
}
func saveSettings(ctx context.Context, file string, req rpcRequest) error {
	if localBusy() {
		return errors.New("Дождитесь переключения Telegram")
	}
	data, e := os.ReadFile(file)
	if e != nil {
		return errors.New("не удалось прочитать config.json")
	}
	if req.Revision != revision(data) {
		return errors.New("конфигурация изменилась, обновите страницу перед сохранением")
	}
	old, e := parseConfig(data)
	if e != nil {
		return errors.New("некорректный config.json")
	}
	c, e := parseConfig([]byte(req.Settings))
	if e != nil {
		return errors.New("проверьте типы полей формы")
	}
	// The directory from which the root service launches programs is SSH-only.
	c.ToolDir = old.ToolDir
	if (c.Local == managedCache || old.Local == managedCache) && c.Local != old.Local {
		return errors.New("Используйте переключатель локального Telegram API")
	}
	if old.Local == managedCache && c.Token != "" && c.Token != old.Token {
		return errors.New("Для смены токена сначала вернитесь к облачному API")
	}
	if c.Token == "" {
		c.Token = old.Token
	}
	if e := c.CoverKeys.merge(old.CoverKeys); e != nil {
		return e
	}
	if err := c.validateFamily(); err != nil {
		return err
	}
	if c.family() && (c.Family.Group != old.Family.Group || c.Token != old.Token || len(c.Users) == 0 || !old.owner(c.Users[0])) {
		if _, err := c.groupInfo(ctx, c.Family.Group); err != nil {
			return err
		}
	}
	body, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(file), ".config.*")
	if e != nil {
		return errors.New("невозможно создать временный файл настроек")
	}
	name := tmp.Name()
	defer os.Remove(name)
	_, e = tmp.Write(append(body, '\n'))
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e != nil || ce != nil {
		return errors.New("не удалось записать настройки")
	}
	if _, e = readConfig(name, true); e != nil {
		return e
	}
	current, e := os.ReadFile(file)
	if e != nil || revision(current) != req.Revision {
		return errors.New("настройки изменились, обновите страницу")
	}
	if e = os.Rename(name, file); e != nil {
		return errors.New("не удалось заменить config.json")
	}
	return nil
}

const initPath = "/etc/init.d/kindlebot"

func serviceAction(ctx context.Context, file, action string) error {
	switch action {
	case "start", "restart", "enable":
		if _, e := loadConfig(file); e != nil {
			return e
		}
	case "stop", "disable":
	default:
		return errors.New("неизвестное действие")
	}
	if e := exec.CommandContext(ctx, initPath, action).Run(); e != nil {
		return errors.New("ошибка службы, проверьте logread -e kindlebot")
	}
	return nil
}
func rpcCall(ctx context.Context, file, method string, req rpcRequest) (Params, error) {
	switch method {
	case "get":
		return publicSettings(file)
	case "setup":
		var p setupRequest
		if json.Unmarshal([]byte(req.Settings), &p) != nil {
			return nil, errors.New("проверьте параметры Kindle")
		}
		switch req.Action {
		case "mt-forget", "mt-login", "mt-status", "mt-check", "mt-password", "mt-logout":
			return mtSetup(file, req.Action, p)
		case "family-group":
			c, e := loadConfig(file)
			if e != nil {
				return nil, e
			}
			return c.groupInfo(ctx, p.Group)
		case "cover-search", "cover-editions":
			cfg, err := loadConfig(file)
			if err != nil {
				return nil, err
			}
			var res coverResults
			if req.Action == "cover-search" && p.Source != "" {
				res, err = catalog.find(ctx, p.Query, p.Source, cfg.CoverKeys)
				for i, h := range res.Hits {
					res.Hits[i].Thumb = imageURL(h.key(), false)
				}
			} else if req.Action == "cover-search" {
				// Older LuCI versions expect numeric Open Library IDs only.
				res, err = catalog.search(ctx, p.Query)
			} else {
				res.Work = p.Work
				err = catalog.editions(ctx, &res)
			}
			if err != nil {
				return nil, err
			}
			return Params{"results": res}, nil
		case "formats":
			c, e := loadConfig(file)
			if e != nil {
				return nil, e
			}
			name, e := cleanName(p.Name)
			if e != nil {
				return nil, e
			}
			if kinds[p.Kind] == "" || p.Size <= 0 || p.Size > c.Max*mib {
				return nil, errors.New("Проверьте тип издания и размер файла")
			}
			q := c.question(name, p.Size, p.Kind, p.Spread, p.Direction)
			var covers []string
			for _, f := range q.Formats {
				if coverAllowed(name, f.Data) {
					covers = append(covers, f.Data)
				}
			}
			return Params{"covers": covers, "formats": q.Formats, "spreads": q.Spreads, "directions": q.Directions, "hint": q.Hint}, nil
		case "local-status":
			return localStatus(ctx, file), nil
		case "local-install", "local-cloud":
			return requestLocal(file, req.Action, p)
		case "prepare", "upload", "discard", "stage", "book-info":
			return uploadAction(ctx, file, req.Action, p)
		default:
			return amazonSetup(ctx, file, req.Action, p)
		}
	case "save":
		if e := saveSettings(ctx, file, req); e != nil {
			return nil, e
		}
		return publicSettings(file)
	case "control":
		if localBusy() {
			return nil, errors.New("Дождитесь переключения Telegram")
		}
		if e := serviceAction(ctx, file, req.Action); e != nil {
			return nil, e
		}
		return Params{"success": true}, nil
	case "status":
		running := exec.CommandContext(ctx, initPath, "running").Run() == nil
		enabled := exec.CommandContext(ctx, initPath, "enabled").Run() == nil
		status := Params{"running": running, "enabled": enabled, "system": systemStats()}
		if ports, err := exec.CommandContext(ctx, "/sbin/uci", "-q", "get", "uhttpd.main.listen_https").Output(); err == nil {
			status["https_port"] = httpsPort(string(ports))
		}
		if data, e := os.ReadFile(file); e == nil {
			if c, e := parseConfig(data); e == nil && c.Root != "" {
				if free := freeSpace(c.Root); free >= 0 {
					status["free"] = free / mib
				}
			}
		}
		return status, nil
	}
	return nil, errors.New("неизвестный метод")
}
func serveRPC(parent context.Context, file, op, method string, r io.Reader, w io.Writer) error {
	enc := json.NewEncoder(w)
	if op == "list" {
		return enc.Encode(Params{"get": Params{}, "save": Params{"settings": "", "revision": ""}, "control": Params{"action": ""}, "setup": Params{"action": "", "settings": ""}, "status": Params{}})
	}
	var req rpcRequest
	if op != "call" || json.NewDecoder(io.LimitReader(r, 128*1024)).Decode(&req) != nil {
		return enc.Encode(Params{"error": "неверный запрос"})
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	result, e := rpcCall(ctx, file, method, req)
	if e != nil {
		result = Params{"error": e.Error()}
	}
	return enc.Encode(result)
}

// LuCI's authenticated cgi-upload writes to the data partition. Only a
// complete upload with a generated name is published to the SQLite worker.
func uploadAction(ctx context.Context, file, action string, p setupRequest) (Params, error) {
	c, e := loadConfig(file)
	if e != nil {
		return nil, e
	}
	if action == "prepare" || action == "stage" {
		p.ID = rand.Text()
	}
	if !accountID.MatchString(p.ID) {
		return nil, errors.New("Неизвестный файл загрузки")
	}
	path := filepath.Join(c.Root, ".kindle-"+p.ID+".part")
	coverPath := filepath.Join(c.Root, ".kindle-"+p.ID+".cover.part")
	if action == "discard" {
		os.Remove(coverPath)
		os.Remove(path)
		return Params{"success": true}, nil
	}
	dest, e := c.dest(p.Choice)
	if e != nil {
		return nil, e
	}
	name, e := cleanName(p.Name)
	if e != nil {
		return nil, e
	}
	output, e := plan(name, p.Choice.Mode)
	if e != nil {
		return nil, e
	}
	ref := p.CoverRef
	if p.CoverID != 0 {
		if ref != "" {
			return nil, errCoverFile
		}
		ref = strconv.FormatInt(p.CoverID, 10)
	}
	if ref != "" && (imageURL(ref, true) == "" || p.CoverSize != 0) {
		return nil, errCoverFile
	}
	if p.CoverSize < 0 || p.CoverSize > maxCover || (p.CoverSize > 0 || ref != "" || action == "stage" || action == "book-info") && !coverAllowed(name, p.Choice.Mode) {
		return nil, errCoverFile
	}
	if p.Choice.Mode == "cover" && p.CoverSize == 0 && ref == "" && action != "stage" && action != "book-info" {
		return nil, errCoverRequired
	}
	if p.Size <= 0 || p.Size > c.Max*mib {
		return nil, errors.New("Файл пуст или больше лимита исходника")
	}
	if _, layout := parseLayout(p.Choice.Mode); !layout && output == name && p.Size > amazonLimit {
		return nil, errTooBig
	}
	if action == "prepare" || action == "stage" {
		if freeSpace(c.Root) < p.Size+p.CoverSize+64*mib {
			return nil, errors.New("Недостаточно места на накопителе")
		}
		files, _ := os.ReadDir(c.Root)
		for _, item := range files {
			id := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(item.Name(), ".kindle-"), ".part"), ".cover")
			if accountID.MatchString(id) && (item.Name() == ".kindle-"+id+".part" || item.Name() == ".kindle-"+id+".cover.part") {
				if st, err := item.Info(); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
					os.Remove(filepath.Join(c.Root, item.Name()))
				}
			}
		}
		task := Params{"id": p.ID, "path": path}
		if p.CoverSize > 0 || action == "stage" {
			task["cover_path"] = coverPath
		}
		return task, nil
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() != p.Size {
		return nil, errors.New("Файл загружен не полностью")
	}
	if e = os.Chmod(path, 0600); e != nil {
		return nil, e
	}
	if action == "book-info" {
		return Params{"query": suggestQuery(path, tidyBookName(name))}, nil
	}
	if action != "upload" {
		return nil, errors.New("Неизвестный шаг загрузки")
	}
	var cover []byte
	if ref != "" {
		cover, e = catalog.download(ctx, ref)
		if e != nil {
			return nil, e
		}
	} else if p.CoverSize > 0 {
		defer os.Remove(coverPath)
		st, err := os.Lstat(coverPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() != p.CoverSize {
			return nil, errCoverFile
		}
		f, err := os.Open(coverPath)
		if err != nil {
			return nil, errCoverFile
		}
		raw, err := io.ReadAll(io.LimitReader(f, p.CoverSize+1))
		f.Close()
		if err != nil || int64(len(raw)) != p.CoverSize {
			return nil, errCoverFile
		}
		cover, err = normalizeCover(raw)
		if err != nil {
			return nil, err
		}
	}
	s, e := openStore(c)
	if e != nil {
		return nil, e
	}
	defer s.Close()
	id, e := s.publish(c.Users[0], nil, dest, p.Choice.Mode, name, output, p.Size, path, cover)
	if e != nil {
		return nil, e
	}
	return Params{"job": id}, nil
}
