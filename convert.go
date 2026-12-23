package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (c Config) tool(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(c.ToolDir, name)
}
func (c Config) command(ctx context.Context, dir, tool string, args ...string) error {
	cmd := exec.CommandContext(ctx, c.tool(tool), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir, "USERPROFILE="+dir, "TMPDIR="+dir, "XDG_CONFIG_HOME="+dir, "GOMAXPROCS=1", "RAYON_NUM_THREADS=1", "GOMEMLIMIT=192MiB")
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}
func extractFB2(src, output string, maxBytes int64) error {
	z, e := zip.OpenReader(src)
	if e != nil {
		return e
	}
	defer z.Close()
	var book *zip.File
	for _, f := range z.File {
		if extension(f.Name) == "fb2" {
			if book != nil {
				return errors.New("в архиве несколько FB2")
			}
			book = f
		}
	}
	if book == nil {
		return errors.New("в архиве нет FB2")
	}
	r, e := book.Open()
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.Create(output)
	if e != nil {
		return e
	}
	_, e = io.Copy(&bounded{f, maxBytes}, r)
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}
func (c Config) native(ctx context.Context, j Job, input, out, dir string) error {
	src, target := extension(j.Source), extension(j.Output)
	if l, ok := parseLayout(j.Mode); ok {
		return c.renderVolume(ctx, j, input, out, dir, l)
	}
	switch {
	case in(src, "fb2 fb2.zip fbz") && in(target, "azw3 epub"):
		if src != "fb2" {
			fb := filepath.Join(dir, "book.fb2")
			if e := extractFB2(input, fb, c.Max*mib); e != nil {
				return e
			}
			input = fb
		}
		if target == "epub" {
			target = "epub3"
		}
		return c.command(ctx, dir, "fbc", "convert", "--to", target, "--output-file", out, input)
	case src == "mobi" && target == "epub":
		return c.importMOBI(ctx, input, out, dir)
	case in(src, "epub azw3 mobi kfx txt") && in(target, "epub azw3"):
		return c.command(ctx, dir, "boko", "convert", input, out)
	case in(src, comics):
		limit := min(2*c.Max*mib, freeSpace(dir)-64*mib)
		if limit <= 0 {
			return errors.New("мало места на диске")
		}
		pages, e := unpackPages(input, dir, src, limit)
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rtl := j.Mode == "manga" || j.Mode == "mangaepub"
		dest := out
		if target == "epub" || target == "azw3" {
			dest = filepath.Join(dir, "volume.cbz")
		}
		f, e := os.Create(dest)
		if e != nil {
			return e
		}
		w := &bounded{f, min(c.Max*mib, freeSpace(dir)-32*mib)}
		if target == "pdf" {
			e = makePDF(pages, w, j.Mode)
		} else {
			e = makeCBZ(pages, w)
		}
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if dest == out {
			return nil
		}
		mode := "0"
		if rtl {
			mode = "1"
		}
		epub := out
		if target == "azw3" {
			epub = filepath.Join(dir, "volume.epub")
		}
		e = c.command(ctx, dir, "go-comic-converter", "-ignore-config", "-input", dest, "-output", epub, "-profile", "KPW12", "-workers", "1", "-mode", mode, "-doublepagemode", "0", "-crop=0", "-noblankimage=0", "-titlepage", "0", "-limitmb", "0", "-title", strings.TrimSuffix(j.Source, filepath.Ext(j.Source)))
		if e != nil {
			return e
		}
		if target == "azw3" {
			return c.command(ctx, dir, "boko", "convert", epub, out)
		}
		return nil
	}
	return fmt.Errorf("для %s → %s нужен Calibre", src, target)
}
func (c Config) calibre(ctx context.Context, j Job, input, out, dir string) error {
	if err := os.Chmod(input, 0644); err != nil {
		return err
	}
	target := filepath.Join(dir, "calibre")
	if err := os.Mkdir(target, 0700); err != nil {
		return err
	}
	if err := os.Chmod(target, 0777); err != nil {
		return err
	}
	ext := extension(j.Source)
	if ext == "fb2.zip" {
		ext = "fbz"
	}
	name := "kindle-" + strings.ToLower(nonce())
	filename := "result." + extension(j.Output)
	args := []string{"run", "--rm", "--name", name, "--network=none", "--user=65534:65534", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only", "--tmpfs=/tmp:rw,nosuid,nodev,size=64m,mode=1777", "--pids-limit=128", "--memory=" + c.Memory, "--cpus=1", "--ulimit", fmt.Sprintf("fsize=%d:%d", c.Max*mib, c.Max*mib), "--mount", "type=bind,src=" + input + ",dst=/input." + ext + ",readonly", "--mount", "type=bind,src=" + target + ",dst=/work", "--workdir=/work", "-e", "HOME=/work", "-e", "TMPDIR=/work", c.Image, "/input." + ext, "/work/" + filename, "--output-profile", "tablet", "--title=" + strings.TrimSuffix(j.Source, filepath.Ext(j.Source))}
	if in(ext, comics) {
		args = append(args, "--comic-image-size", "1264x1680", "--output-format", "jpg")
		if j.Mode == "manga" {
			args = append(args, "--right2left")
		}
	}
	if e := exec.CommandContext(ctx, "docker", args...).Run(); e != nil {
		if ctx.Err() != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = exec.CommandContext(cleanup, "docker", "rm", "-f", name).Run()
		}
		return fmt.Errorf("Calibre: %w", e)
	}
	return os.Rename(filepath.Join(target, filename), out)
}
func validOutput(file, ext string, limit int64) error {
	info, e := os.Lstat(file)
	if e != nil || !info.Mode().IsRegular() || info.Size() < 6 || info.Size() > limit {
		return errors.New("неверный размер результата")
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	head := make([]byte, 68)
	n, _ := io.ReadFull(f, head)
	if ext == "pdf" && bytes.HasPrefix(head, []byte("%PDF-")) || ext == "azw3" && n == 68 && string(head[60:]) == "BOOKMOBI" {
		return nil
	}
	if ext == "epub" || ext == "cbz" {
		z, e := zip.NewReader(f, info.Size())
		if e != nil {
			return e
		}
		for _, item := range z.File {
			if ext == "epub" && item.Name == "META-INF/container.xml" || ext == "cbz" && !item.FileInfo().IsDir() {
				return nil
			}
		}
	}
	return errors.New("конвертер не создал валидный " + ext)
}
func (c Config) convert(ctx context.Context, j Job, folder string) (string, error) {
	src := filepath.Join(folder, "source")
	_, layout := parseLayout(j.Mode)
	if j.Mode == "cover" && len(j.Cover) == 0 {
		return "", errCoverRequired
	}
	if len(j.Cover) > 0 && !coverAllowed(j.Source, j.Mode) {
		return "", errLayout
	}
	if j.Source == j.Output && !layout && j.Mode != "cover" {
		return src, nil
	}
	cached := filepath.Join(folder, "converted")
	ext := extension(j.Output)
	if validOutput(cached, ext, c.Max*mib) == nil {
		return cached, nil
	}
	work := filepath.Join(folder, "work")
	if e := os.Mkdir(work, 0700); e != nil {
		return "", e
	}
	defer os.RemoveAll(work)
	input := filepath.Join(work, "input."+extension(j.Source))
	out := filepath.Join(work, "output."+ext)
	if e := os.Link(src, input); e != nil {
		f, er := os.Create(input)
		if er != nil {
			return "", er
		}
		er = copyLocal(folder, "source", f)
		ce := f.Close()
		if er != nil {
			return "", er
		}
		if ce != nil {
			return "", ce
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	defer cancel()
	// Render covers with the pages for scans. For reflowable EPUB, modify
	// only the package and cover resources after the final converter.
	if j.Mode == "cover" && ext == "pdf" {
		j.Mode = "pdf-whole-ltr"
		layout = true
	}
	if j.Mode == "auto" && len(j.Cover) > 0 && in(extension(j.Source), comics) {
		j.Mode = "pdf-whole-ltr"
		layout = true
	}
	var e error
	if j.Mode == "cover" {
		out = input
	} else {
		e = c.native(ctx, j, input, out, work)
	}
	if e == nil {
		e = validOutput(out, ext, c.Max*mib)
	}
	if e != nil && !layout && j.Mode != "cover" && c.Image != "" && ctx.Err() == nil && in(ext, "epub azw3") {
		os.Remove(out)
		if fallback := c.calibre(ctx, j, input, out, work); fallback != nil {
			return "", fmt.Errorf("%v; %w", e, fallback)
		}
		e = validOutput(out, ext, c.Max*mib)
	}
	if e != nil {
		return "", e
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !layout && ext == "epub" && len(j.Cover) > 0 {
		covered := filepath.Join(work, "covered.epub")
		if e = coverEPUB(ctx, out, covered, j.Cover, min(c.Max*mib, freeSpace(work)-32*mib)); e != nil {
			return "", errCoverBook
		}
		if e = validOutput(covered, "epub", c.Max*mib); e != nil {
			return "", errCoverBook
		}
		out = covered
	}
	if e = os.Rename(out, cached); e != nil {
		return "", e
	}
	return cached, nil
}
