package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const internalData = "/opt/kindlebot/data"
const oldData = "/mnt/storage/kindlebot"

type storageOption struct {
	Path string `json:"path"`
	Free int64  `json:"free"`
}

func existingDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir() && filepath.IsAbs(p) && !strings.Contains(p, ",")
}

// Only create app-owned directories on the system disk or mounted Linux filesystems.
func dataPaths(mounts string) []string {
	paths := []string{internalData}
	for _, line := range strings.Split(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !strings.HasPrefix(f[0], "/dev/") || !slices.Contains([]string{"ext4", "ext3", "f2fs", "btrfs", "xfs"}, f[2]) || !slices.Contains(strings.Split(f[3], ","), "rw") {
			continue
		}
		m := f[1]
		if filepath.Dir(m) != "/mnt" || filepath.Clean(m) != m || strings.ContainsAny(m, "\\,") {
			continue
		}
		paths = append(paths, filepath.Join(m, "kindlebot"))
	}
	return paths
}

func storageOptions() []storageOption {
	mounts, _ := os.ReadFile("/proc/mounts")
	var out []storageOption
	for _, p := range dataPaths(string(mounts)) {
		parent := filepath.Dir(p)
		if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
			continue
		}
		if st, err := os.Lstat(p); err == nil && !st.IsDir() || err != nil && !os.IsNotExist(err) {
			continue
		}
		if n := freeSpace(parent); n >= 0 {
			out = append(out, storageOption{p, n / mib})
		}
	}
	return out
}

func suggestDataDir(c Config, options []storageOption) string {
	// Never silently move a configured installation, even if a disk went offline.
	if configured(c.Token) || c.Root != oldData || existingDir(c.Root) {
		return ""
	}
	var best storageOption
	for _, opt := range options {
		if existingDir(opt.Path) {
			return opt.Path
		}
		if opt.Free > best.Free {
			best = opt
		}
	}
	return best.Path
}

func checkDataDir(p string, saving bool) error {
	if existingDir(p) {
		return nil
	}
	if saving {
		for _, opt := range storageOptions() {
			if p == opt.Path {
				if err := os.Mkdir(p, 0700); err != nil && !os.IsExist(err) {
					return fmt.Errorf("не удалось создать %s: проверьте свободное место и права записи", p)
				}
				if existingDir(p) {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("Ресурсы → Каталог данных: папка %q недоступна. Проверьте подключение накопителя или выберите предложенный путь и сохраните настройки", p)
}
