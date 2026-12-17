// Build the pinned upstream CLI without its eagerly loaded MuPDF dependency.
// Only a temporary copy is changed. The Go module cache stays read-only.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const module = "github.com/celogeek/go-comic-converter/v3@v3.6.0"

func build() error {
	if len(os.Args) != 3 {
		return fmt.Errorf("usage: go run ./tools/buildcomic OS/ARCH OUTPUT_DIR")
	}
	target := strings.Split(os.Args[1], "/")
	if len(target) != 2 {
		return fmt.Errorf("bad target")
	}
	out, e := filepath.Abs(os.Args[2])
	if e != nil {
		return e
	}
	raw, e := exec.Command("go", "mod", "download", "-json", module).Output()
	if e != nil {
		return fmt.Errorf("download %s: %w %s", module, e, raw)
	}
	var mod struct{ Dir, Sum string }
	if json.Unmarshal(raw, &mod) != nil || mod.Sum != "h1:Q64GDPLk+kkDly47rgH1BMN9qK2c8hAC3c53NwJCkFU=" {
		return fmt.Errorf("unexpected module checksum")
	}
	tmp, e := os.MkdirTemp("", "comic-build-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	if e = os.CopyFS(tmp, os.DirFS(mod.Dir)); e != nil {
		return e
	}
	file := filepath.Join(tmp, "internal", "pkg", "epubimageprocessor", "loader.go")
	b, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	src, _, ok := strings.Cut(string(b), "// extract image from a pdf")
	if !ok {
		return fmt.Errorf("upstream loader changed")
	}
	src = strings.Replace(src, `"github.com/gen2brain/go-fitz"`, "", 1)
	src = strings.Replace(src, "return e.loadPdf()", `return 0,nil,errors.New("PDF input disabled in KindleDeliveryBot build")`, 1)
	if e = os.WriteFile(file, []byte(src), 0644); e != nil {
		return e
	}
	if e = os.MkdirAll(out, 0755); e != nil {
		return e
	}
	name := "go-comic-converter"
	if target[0] == "windows" {
		name += ".exe"
	}
	cmd := exec.Command("go", "build", "-trimpath", "-tags", "nocgo", "-ldflags", "-s -w", "-o", filepath.Join(out, name), ".")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "GOOS="+target[0], "GOARCH="+target[1], "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if e = cmd.Run(); e != nil {
		return e
	}
	licenses, _ := filepath.Glob(filepath.Join(tmp, "LICENSE*"))
	if len(licenses) == 0 {
		return fmt.Errorf("no upstream license")
	}
	data, e := os.ReadFile(licenses[0])
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(out, "LICENSE-go-comic-converter"), data, 0644)
}
func main() {
	if e := build(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
