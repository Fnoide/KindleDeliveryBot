package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type pairing struct {
	ID          string `json:"id"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Fingerprint string `json:"fingerprint"`
}

// The caller supplies only a device ID, never a path for a privileged write.
func pairDevice(ctx context.Context, dir, action string, p pairing) (Params, error) {
	if !idPattern.MatchString(p.ID) || strings.EqualFold(p.ID, "known_hosts") {
		return nil, errors.New("укажите ID устройства из 1–20 латинских букв, цифр, _ или - (кроме known_hosts)")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("не удалось создать каталог ключей")
	}
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() {
		return nil, errors.New("проверьте каталог ключей SSH")
	}
	key, known := filepath.Join(dir, p.ID), filepath.Join(dir, "known_hosts")
	for _, file := range []string{key, key + ".pub", known} {
		if st, e := os.Lstat(file); e == nil && !st.Mode().IsRegular() || e != nil && !os.IsNotExist(e) {
			return nil, fmt.Errorf("ожидался обычный файл %s", file)
		}
	}
	if action == "key" {
		pub, e := prepareIdentity(ctx, key)
		if e != nil {
			return nil, e
		}
		return Params{"public_key": pub}, nil
	}
	if !hostPattern.MatchString(p.Host) || len(p.Host) > 253 || !idPattern.MatchString(p.User) || p.Port < 1 || p.Port > 65535 {
		return nil, errors.New("проверьте IP или имя Kindle, порт и пользователя SSH")
	}
	d := Device{Host: strings.ToLower(p.Host), Port: p.Port, User: p.User, Key: key, Known: known}
	if action == "test" {
		if err := testKindle(ctx, d); err != nil {
			return nil, err
		}
		return Params{"success": true}, nil
	}
	if action != "probe" && action != "trust" {
		return nil, errors.New("неизвестное действие подключения")
	}
	addr := d.Host
	if d.Port != 22 {
		addr = net.JoinHostPort(addr, strconv.Itoa(d.Port))
	}
	// A fresh probe on confirmation binds the user's choice to the current endpoint.
	cmd := exec.CommandContext(ctx, "ssh-keyscan", "-T", "3", "-t", "ed25519,ecdsa,rsa", "-p", strconv.Itoa(d.Port), d.Host)
	var out strings.Builder
	cmd.Stdout = &bounded{&out, 32768}
	if e := cmd.Run(); e != nil {
		if errors.Is(e, exec.ErrNotFound) {
			return nil, errors.New("установите пакет openssh-client-utils на NanoPi")
		}
		return nil, errors.New("Kindle не отвечает. Проверьте Wi-Fi, адрес, порт и запуск SSH-сервера на ридере")
	}
	return pinHost(ctx, known, addr, out.String(), action, p.Fingerprint)
}

func prepareIdentity(ctx context.Context, key string) (string, error) {
	if _, e := os.Lstat(key); os.IsNotExist(e) {
		if _, e = os.Lstat(key + ".pub"); !os.IsNotExist(e) {
			return "", errors.New("сохранился только публичный ключ. Восстановите приватный ключ или выберите новый ID")
		}
		tmp, e := os.MkdirTemp(filepath.Dir(key), ".generate-")
		if e != nil {
			return "", e
		}
		defer os.RemoveAll(tmp)
		file := filepath.Join(tmp, "key")
		if exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "kindlebot", "-f", file).Run() != nil {
			return "", errors.New("ошибка создания ключа. Проверьте пакет openssh-keygen и свободное место")
		}
		// Publish without replacing a key created by another RPC.
		if err := os.Link(file, key); err != nil {
			return "", errors.New("не удалось сохранить ключ. Проверьте файловую систему и повторите попытку")
		}
	}
	data, e := exec.CommandContext(ctx, "ssh-keygen", "-y", "-P", "", "-f", key).Output()
	if e != nil {
		return "", errors.New("не удалось прочитать приватный ключ. Проверьте права 600 и отсутствие пароля")
	}
	parts := strings.Fields(string(data))
	if len(parts) < 2 {
		return "", errors.New("неверный формат ключа")
	}
	pub := parts[0] + " " + parts[1] + " kindlebot"
	f, e := os.OpenFile(key+".pub", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if e == nil {
		_, e = f.WriteString(pub + "\n")
		if err := f.Close(); err != nil || e != nil {
			return "", errors.New("не удалось записать публичный ключ")
		}
	} else if !os.IsExist(e) {
		return "", e
	}
	return pub, nil
}

func pinHost(ctx context.Context, known, addr, scan, action, confirmed string) (Params, error) {
	var keys []string
	for _, alg := range []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa"} {
		for _, line := range strings.Split(scan, "\n") {
			f := strings.Fields(line)
			if len(f) != 3 || f[1] != alg || !strings.EqualFold(f[0], addr) {
				continue
			}
			raw, e := base64.StdEncoding.Strict().DecodeString(f[2])
			if e == nil && len(raw) > 16 {
				keys = append(keys, alg+" "+f[2])
			}
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("сервер не предложил поддерживаемый SSH-ключ")
	}
	// Serialize check and append across rpcd processes.
	lock, e := os.MkdirTemp(filepath.Dir(known), ".pin-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(lock)
	sentinel := known + ".lock"
	if e = os.Mkdir(sentinel, 0700); e != nil {
		return nil, errors.New("уже выполняется подключение, повторите попытку")
	}
	defer os.Remove(sentinel)
	data, e := os.ReadFile(known)
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	selected := keys[0]
	trusted := false
	if len(data) > 0 {
		found, err := exec.CommandContext(ctx, "ssh-keygen", "-F", addr, "-f", known).Output()
		if err != nil && (ctx.Err() != nil || !isExitOne(err)) {
			return nil, errors.New("не удалось проверить known_hosts")
		}
		if len(found) > 0 {
			for _, line := range strings.Split(string(found), "\n") {
				f := strings.Fields(line)
				if len(f) >= 3 && slices.Contains(keys, f[1]+" "+f[2]) {
					trusted = true
					selected = f[1] + " " + f[2]
					break
				}
			}
			if !trusted {
				return nil, errors.New("ключ Kindle изменился. Проверьте IP и отпечаток ридера. Старая запись known_hosts сохранена")
			}
		}
	}
	alg, blob, _ := strings.Cut(selected, " ")
	raw, _ := base64.StdEncoding.DecodeString(blob)
	sum := sha256.Sum256(raw)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	if action == "trust" {
		if confirmed != fp {
			return nil, errors.New("отпечаток изменился. Повторите проверку Kindle")
		}
		if !trusted {
			if len(data) > 0 && data[len(data)-1] != '\n' {
				data = append(data, '\n')
			}
			updated := filepath.Join(lock, "hosts")
			if e = os.WriteFile(updated, append(data, []byte(addr+" "+selected+"\n")...), 0600); e != nil {
				return nil, e
			}
			if e = os.Rename(updated, known); e != nil {
				return nil, e
			}
			trusted = true
		}
	}
	return Params{"algorithm": alg, "fingerprint": fp, "trusted": trusted}, nil
}
func isExitOne(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func testKindle(ctx context.Context, d Device) error {
	for _, file := range []string{d.Key, d.Known} {
		if st, e := os.Stat(file); e != nil || st.Size() == 0 {
			return errors.New("сначала подготовьте ключ и нажмите «Подключить Kindle»")
		}
	}
	cmd := kindleSSH(ctx, d, 3, "test -d /mnt/us/documents && test -w /mnt/us || exit 44; command -v sha256sum >/dev/null || exit 41; echo kindlebot-ok")
	var out, diag strings.Builder
	cmd.Stdout = &bounded{&out, 4096}
	cmd.Stderr = &bounded{&diag, 8192}
	err := cmd.Run()
	if err == nil && strings.TrimSpace(out.String()) == "kindlebot-ok" {
		return nil
	}
	if cmd.ProcessState != nil {
		switch cmd.ProcessState.ExitCode() {
		case 44:
			return errors.New("Kindle подключён, но /mnt/us недоступен для записи или отсутствует documents. Отключите USB-накопитель")
		case 41:
			return errors.New("на Kindle отсутствует sha256sum")
		}
	}
	msg := strings.ToLower(diag.String())
	if strings.Contains(msg, "permission denied") {
		return errors.New("Kindle отклонил вход. Проверьте пользователя и публичный ключ в authorized_keys на ридере")
	}
	if strings.Contains(msg, "host key") || strings.Contains(msg, "identification has changed") {
		return errors.New("ключ сервера не подтверждён или изменился. Проверьте отпечаток через «Подключить Kindle»")
	}
	return errors.New("не удалось проверить Kindle. Проверьте Wi-Fi, порт, SSH-сервер и доступ к оболочке")
}
