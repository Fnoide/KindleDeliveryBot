package main

import (
	"errors"
	"golang.org/x/sys/windows"
)

func runServer(args, env []string) error {
	return errors.New("сервер работает на OpenWrt")
}

func freeSpace(dir string) int64 {
	var n uint64
	p, e := windows.UTF16PtrFromString(dir)
	if e != nil || windows.GetDiskFreeSpaceEx(p, &n, nil, nil) != nil {
		return -1
	}
	return int64(n)
}
func priority(n int) error   { return nil }
func availableMemory() int64 { return -1 }
func systemStats() string    { return "RAM и температура доступны на OpenWrt" }
