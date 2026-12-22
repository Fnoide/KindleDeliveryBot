package main

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"strconv"
	"strings"
)

func freeSpace(dir string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
func priority(n int) error               { return unix.Setpriority(unix.PRIO_PROCESS, 0, n) }
func runServer(args, env []string) error { return unix.Exec(args[0], args, env) }
func systemStats() string {
	mem, temp := "н/д", "н/д"
	b, _ := os.ReadFile("/proc/meminfo")
	for _, s := range strings.Split(string(b), "\n") {
		var kb int64
		if _, e := fmt.Sscanf(s, "MemAvailable: %d kB", &kb); e == nil {
			mem = fmt.Sprintf("%d МиБ", kb/1024)
			break
		}
	}
	t, _ := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if value, e := strconv.ParseFloat(strings.TrimSpace(string(t)), 64); e == nil {
		temp = fmt.Sprintf("%.1f °C", value/1000)
	}
	return "Доступно RAM — " + mem + "\nТемпература (zone0) — " + temp
}
