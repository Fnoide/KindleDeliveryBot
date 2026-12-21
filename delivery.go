package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type lineWriter struct {
	w   io.Writer
	col int
}

func (l *lineWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if l.col == 76 {
			if _, e := io.WriteString(l.w, "\r\n"); e != nil {
				return total, e
			}
			l.col = 0
		}
		n, e := l.w.Write(p[:min(76-l.col, len(p))])
		total += n
		l.col += n
		p = p[n:]
		if e != nil {
			return total, e
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}
func compose(w io.Writer, from, to, name string, src io.Reader) error {
	body := multipart.NewWriter(w)
	if _, e := fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nSubject: Kindle Delivery\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", from, to, time.Now().Format(time.RFC1123Z), nonce(), strings.SplitN(from, "@", 2)[1], body.Boundary()); e != nil {
		return e
	}
	typ := map[string]string{"epub": "application/epub+zip", "pdf": "application/pdf", "txt": "text/plain", "html": "text/html", "htm": "text/html", "rtf": "application/rtf", "doc": "application/msword", "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}[extension(name)]
	if typ == "" {
		return errors.New("Amazon не принимает этот формат")
	}
	part, e := body.CreatePart(textproto.MIMEHeader{"Content-Type": {typ}, "Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": name})}, "Content-Transfer-Encoding": {"base64"}})
	if e != nil {
		return e
	}
	buffer := bufio.NewWriterSize(part, 32768)
	enc := base64.NewEncoder(base64.StdEncoding, &lineWriter{w: buffer})
	if _, e = io.Copy(enc, src); e != nil {
		return e
	}
	if e = enc.Close(); e != nil {
		return e
	}
	if e = buffer.Flush(); e != nil {
		return e
	}
	return body.Close()
}
func sendMail(ctx context.Context, m *MailConfig, j Job, file string) error {
	if m == nil || !kindleAddress.MatchString(j.Dest.Email) {
		return errors.New("проверьте SMTP и адрес Kindle")
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if info.Size() > m.Limit*mib {
		return errors.New("вложение превышает лимит почты, используйте Wi-Fi")
	}
	conf := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	dial := net.Dialer{Timeout: 20 * time.Second}
	conn, e := dial.DialContext(ctx, "tcp", net.JoinHostPort(m.Host, strconv.Itoa(m.Port)))
	if e != nil {
		return errors.New("SMTP недоступен")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Minute))
	if m.Security == "ssl" {
		conn = tls.Client(conn, conf)
	}
	s, e := smtp.NewClient(conn, m.Host)
	if e != nil {
		return errors.New("нет соединения с SMTP")
	}
	defer s.Close()
	if m.Security == "starttls" {
		if e = s.StartTLS(conf); e != nil {
			return errors.New("SMTP не подтвердил STARTTLS")
		}
	}
	if e = s.Auth(smtp.PlainAuth("", m.User, m.Password, m.Host)); e != nil {
		return errors.New("SMTP отклонил авторизацию, проверьте пароль приложения и поддержку AUTH PLAIN")
	}
	if s.Mail(m.Sender) != nil || s.Rcpt(j.Dest.Email) != nil {
		return errors.New("SMTP отклонил адрес")
	}
	w, e := s.Data()
	if e != nil {
		return errors.New("SMTP отклонил отправку")
	}
	if compose(w, m.Sender, j.Dest.Email, j.Output, f) != nil || w.Close() != nil {
		return errors.New("SMTP не подтвердил письмо, проверьте почту перед повтором")
	}
	_ = s.Quit()
	return nil
}

var offline = errors.New("Kindle недоступен. Проверьте Wi-Fi и SSH. Повторю автоматически.")

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
func script(dir, name, sum string) string {
	return "set -eu\ndir=" + quote(dir) + "\nname=" + quote(name) + "\nhash=" + quote(sum) + `
case "$dir" in /mnt/us/*) [ -d /mnt/us/documents ] || exit 44 ;; esac
mkdir -p "$dir"
cd "$dir"
command -v sha256sum >/dev/null || exit 41
if [ -e "$name" ]; then
 actual=$(sha256sum < "$name")
 [ "${actual%% *}" = "$hash" ] && exit 0
 exit 42
fi
tmp=".kdb-$hash.part"
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
actual=$(sha256sum < "$tmp")
[ "${actual%% *}" = "$hash" ] || exit 43
mv "$tmp" "$name"
`
}
func (c Config) push(ctx context.Context, j Job, file string) error {
	d, ok := c.Devices[j.Dest.Device]
	allowed := false
	for _, f := range d.Folders {
		if f == j.Dest.Folder && validFolder(f) {
			allowed = true
		}
	}
	if !ok || !allowed || filepath.Base(j.Output) != j.Output || strings.ContainsAny(j.Output, "/\\") {
		return errors.New("профиль или папка недоступны")
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return e
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := kindleSSH(ctx, d, 8, script(j.Dest.Path, j.Output, fmt.Sprintf("%x", h.Sum(nil))))
	var stderr strings.Builder
	cmd.Stderr = &bounded{&stderr, 8192}
	cmd.Stdin = f
	if e = cmd.Run(); e == nil {
		return nil
	}
	if ctx.Err() != nil {
		return offline
	}
	if cmd.ProcessState == nil {
		return errors.New("не удалось запустить OpenSSH")
	}
	switch cmd.ProcessState.ExitCode() {
	case 41:
		return errors.New("на Kindle нет sha256sum")
	case 42:
		return errors.New("другой файл с этим именем уже существует")
	case 43:
		return errors.New("не совпала контрольная сумма")
	case 44:
		return errors.New("раздел /mnt/us недоступен")
	case 255:
		for _, msg := range []string{"host key", "permission denied", "identification has changed", "bad permissions", "bad configuration", "no such identity"} {
			if strings.Contains(strings.ToLower(stderr.String()), msg) {
				return errors.New("проверьте ключ SSH и known_hosts")
			}
		}
		return offline
	}
	return errors.New("ошибка записи на Kindle")
}

func kindleSSH(ctx context.Context, d Device, timeout int, command string) *exec.Cmd {
	program := "ssh"
	if _, err := os.Stat("/usr/libexec/ssh-openssh"); err == nil {
		program = "/usr/libexec/ssh-openssh"
	}
	return exec.CommandContext(ctx, program, "-F", "/dev/null", "-T", "-oBatchMode=yes", "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=yes", "-oConnectTimeout="+strconv.Itoa(timeout), "-oServerAliveInterval=15", "-oServerAliveCountMax=2", "-oGlobalKnownHostsFile=/dev/null", "-oUserKnownHostsFile="+d.Known, "-p", strconv.Itoa(d.Port), "-i", d.Key, d.User+"@"+d.Host, command)
}
