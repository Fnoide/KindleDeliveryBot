package main

import "golang.org/x/sys/windows"

func freeSpace(dir string) int64 {
	var n uint64
	p, e := windows.UTF16PtrFromString(dir)
	if e != nil || windows.GetDiskFreeSpaceEx(p, &n, nil, nil) != nil {
		return -1
	}
	return int64(n)
}
func priority(n int) error { return nil }
func systemStats() string  { return "RAM и температура доступны на OpenWrt" }
