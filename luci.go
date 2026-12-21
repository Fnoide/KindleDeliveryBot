package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// rpcd invokes the plugin once per call. Configuration passes via stdin only.
// No credentials are returned to LuCI, even to administrators.
type rpcRequest struct {
	Settings string `json:"settings"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
}

func revision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func configured(s string) bool    { return s != "" && !strings.Contains(s, "REPLACE_ME") }

func publicSettings(file string) (Params, error) {
	data, e := os.ReadFile(file)
	if e != nil {
		return nil, errors.New("не удалось прочитать config.json")
	}
	c, e := parseConfig(data)
	if e != nil {
		return nil, errors.New("исправьте синтаксис config.json по SSH")
	}
	result := Params{"revision": revision(data), "has_token": configured(c.Token), "has_password": false}
	options := storageOptions()
	result["storage"] = options
	result["suggested"] = suggestDataDir(c, options)
	c.Token = ""
	if c.SMTP != nil {
		result["has_password"] = configured(c.SMTP.Password)
		c.SMTP.Password = ""
	}
	// Wrapping JSON as a string avoids ubus converting empty arrays and large IDs.
	settings, e := json.Marshal(c)
	if e != nil {
		return nil, e
	}
	result["settings"] = string(settings)
	return result, nil
}
func saveSettings(ctx context.Context, file string, req rpcRequest) error {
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
	if c.Token == "" {
		c.Token = old.Token
	}
	if c.SMTP != nil && c.SMTP.Password == "" && old.SMTP != nil && configured(old.SMTP.Password) {
		if c.SMTP.Host != old.SMTP.Host || c.SMTP.Port != old.SMTP.Port || c.SMTP.Security != old.SMTP.Security || c.SMTP.User != old.SMTP.User {
			return errors.New("при смене сервера или логина SMTP введите пароль заново")
		}
		c.SMTP.Password = old.SMTP.Password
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
	dir := filepath.Join(filepath.Dir(file), "keys")
	for id, d := range c.Devices {
		if d.Key == filepath.Join(dir, id) {
			if _, err := os.Lstat(d.Key); os.IsNotExist(err) {
				if _, err := pairDevice(ctx, dir, "key", pairing{ID: id}); err != nil {
					return err
				}
			}
		}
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
		var p pairing
		if json.Unmarshal([]byte(req.Settings), &p) != nil {
			return nil, errors.New("проверьте параметры Kindle")
		}
		return pairDevice(ctx, filepath.Join(filepath.Dir(file), "keys"), req.Action, p)
	case "save":
		if e := saveSettings(ctx, file, req); e != nil {
			return nil, e
		}
		return publicSettings(file)
	case "control":
		if e := serviceAction(ctx, file, req.Action); e != nil {
			return nil, e
		}
		return Params{"success": true}, nil
	case "status":
		running := exec.CommandContext(ctx, initPath, "running").Run() == nil
		enabled := exec.CommandContext(ctx, initPath, "enabled").Run() == nil
		status := Params{"running": running, "enabled": enabled, "system": systemStats()}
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
