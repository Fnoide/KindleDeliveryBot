package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cyrgim/stk"
)

const amazonLimit = 200_000_000

var errTooBig = errors.New("Файл для Send to Kindle больше 200 МБ. Разделите его на тома или уменьшите размер")
var accountID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func targetID(account, serial string) string { return revision([]byte(account + "\x00" + serial))[:20] }

func (c Config) enabled(d Dest) bool {
	current, ok := c.Targets[targetID(d.Account, d.Serial)]
	return ok && d.Serial != "" && d.Account != "" && current.Account == d.Account && current.Serial == d.Serial
}

// Limit the unofficial client's requests to Amazon HTTPS endpoints. Never
// forward signed headers on a redirect or expose remote errors to Telegram.
type amazonTransport struct{ base http.RoundTripper }

func (t amazonTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	allowed := host == "api.amazon.com" || host == "firs-ta-g7g.amazon.com" || host == "stkservice.amazon.com"
	if req.Method == "PUT" {
		allowed = strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazon.com")
	}
	if !allowed || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" && req.URL.Port() != "443" {
		return nil, errors.New("неизвестный адрес Send to Kindle")
	}
	return t.base.RoundTrip(req)
}
func amazonHTTP() *http.Client {
	return &http.Client{Transport: amazonTransport{http.DefaultTransport}, Timeout: 20 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func loadAccount(dir, id string) (*stk.Client, error) {
	missing := errors.New("Подключите аккаунт Amazon заново в LuCI")
	if !accountID.MatchString(id) {
		return nil, missing
	}
	f, err := os.Open(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil, missing
	}
	defer f.Close()
	client, err := stk.Load(f)
	if err != nil {
		return nil, missing
	}
	client.SetHTTPClient(amazonHTTP())
	return client, nil
}

func (c Config) deliver(ctx context.Context, j Job, path string) error {
	if !c.enabled(j.Dest) {
		return errors.New("Kindle отключён, выберите устройство заново")
	}
	client, e := loadAccount(c.accountDir, j.Dest.Account)
	if e != nil {
		return e
	}
	return sendDocument(ctx, client, j, path)
}
func sendDocument(ctx context.Context, client *stk.Client, j Job, path string) error {
	format := extension(j.Output)
	if !in(format, amazon) || j.Dest.Serial == "" {
		return errors.New("Проверьте устройство и формат Send to Kindle")
	}
	f, e := os.Open(path)
	if e != nil {
		return errors.New("Не удалось открыть книгу")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("Книга недоступна или пуста")
	}
	if st.Size() > amazonLimit {
		return errTooBig
	}
	sku, e := client.Send(ctx, stk.Document{Content: f, Size: st.Size(), Title: strings.TrimSuffix(j.Output, filepath.Ext(j.Output)), Format: strings.ToUpper(format), Targets: []string{j.Dest.Serial}})
	if e != nil || sku == "" {
		var api *stk.APIError
		if errors.As(e, &api) {
			if api.Status == 413 {
				return errTooBig
			}
			if api.Status == 401 || api.Status == 403 {
				return errors.New("Amazon отклонил запрос. Проверьте часы NanoPi и подключение Amazon в LuCI")
			}
			return fmt.Errorf("Send to Kindle вернул HTTP %d. Проверьте формат и библиотеку перед повтором", api.Status)
		}
		return errors.New("Нет подтверждения от Send to Kindle. Перед повтором проверьте библиотеку Amazon")
	}
	return nil
}

// Login attempts expire and can be consumed only once. The browser only gets
// a sign-in URL and a random identifier. The verifier never leaves the router.
func loginStart(dir string) (Params, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	items, _ := os.ReadDir(dir)
	for _, item := range items {
		if accountID.MatchString(item.Name()) {
			if st, err := item.Info(); err == nil && time.Since(st.ModTime()) > 10*time.Minute {
				os.Remove(filepath.Join(dir, item.Name()))
			}
		}
	}
	id := rand.Text()
	verifier, e := stk.NewVerifier()
	if e != nil {
		return nil, e
	}
	if e = os.WriteFile(filepath.Join(dir, id), []byte(verifier), 0600); e != nil {
		return nil, e
	}
	return Params{"login": id, "url": stk.SignInURL(verifier)}, nil
}
func completeLogin(ctx context.Context, dir, pending, id, redirect string, h *http.Client) (string, error) {
	expired := errors.New("Ссылка устарела. Начните вход в Amazon заново")
	if !accountID.MatchString(id) {
		return "", expired
	}
	redirect = strings.TrimSpace(redirect)
	u, e := url.Parse(redirect)
	if e != nil || u.Scheme != "https" || u.Host != "www.amazon.com" || u.User != nil || strings.TrimSuffix(u.Path, "/") != "/gp/sendtokindle" {
		return "", errors.New("Скопируйте полный адрес страницы Amazon после входа")
	}
	code, e := stk.AuthorizationCode(redirect)
	if e != nil {
		return "", errors.New("В адресе нет кода Amazon. Завершите вход и скопируйте адрес целиком")
	}
	path := filepath.Join(pending, id)
	st, e := os.Stat(path)
	if e != nil || time.Since(st.ModTime()) > 10*time.Minute {
		return "", expired
	}
	verifier, e := os.ReadFile(path)
	if e != nil || os.Remove(path) != nil {
		return "", expired
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	client, e := stk.Register(ctx, code, string(verifier), stk.WithDeviceName("KindleDeliveryBot"), stk.WithHTTPClient(h))
	if e != nil {
		return "", errors.New("Amazon не подтвердил привязку. Проверьте время и сеть NanoPi, затем начните вход заново")
	}
	file, e := os.CreateTemp(dir, ".registration-")
	if e != nil {
		return "", e
	}
	defer os.Remove(file.Name())
	e = client.Marshal(file)
	if ce := file.Close(); ce != nil || e != nil {
		return "", errors.New("Не удалось записать привязку Amazon")
	}
	account := rand.Text()
	if e = os.Rename(file.Name(), filepath.Join(dir, account+".json")); e != nil {
		return "", e
	}
	return account, nil
}
func accounts(dir string) []string {
	files, _ := os.ReadDir(dir)
	list := []string{}
	for _, f := range files {
		if id, ok := strings.CutSuffix(f.Name(), ".json"); ok && accountID.MatchString(id) && f.Type().IsRegular() {
			list = append(list, id)
		}
	}
	return list
}
func amazonSetup(ctx context.Context, file, action string, p setupRequest) (Params, error) {
	dir := filepath.Join(filepath.Dir(file), "amazon")
	pending := filepath.Join(dir, ".logins")
	switch action {
	case "login":
		return loginStart(pending)
	case "link":
		id, e := completeLogin(ctx, dir, pending, p.ID, p.URL, amazonHTTP())
		if e != nil {
			return nil, e
		}
		return Params{"account": id}, nil
	case "forget":
		if !accountID.MatchString(p.ID) {
			return nil, errors.New("Неизвестный аккаунт")
		}
		if e := os.Remove(filepath.Join(dir, p.ID+".json")); e != nil {
			return nil, errors.New("Привязка не найдена")
		}
		return Params{"success": true}, nil
	case "devices":
		client, e := loadAccount(dir, p.ID)
		if e != nil {
			return nil, e
		}
		devices, e := client.Devices(ctx)
		if e != nil {
			return nil, errors.New("Не удалось получить устройства. Проверьте сеть и авторизацию Amazon")
		}
		targets := map[string]Dest{}
		for _, device := range devices {
			if device.Serial != "" {
				targets[targetID(p.ID, device.Serial)] = Dest{p.ID, device.Serial, device.Name}
			}
		}
		return Params{"targets": targets}, nil
	}
	return nil, errors.New("Неизвестное действие Amazon")
}
