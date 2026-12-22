package main

import (
	"runtime"
	"slices"
	"testing"
)

func TestStorageSelection(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("OpenWrt paths")
	}
	mounts := "/dev/root / ext4 rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n/dev/sda1 /mnt/usb ext4 rw,relatime 0 0\n/dev/sdb1 /mnt/readonly ext4 ro 0 0\ntmpfs /mnt/ram tmpfs rw 0 0\n"
	if !slices.Equal(dataPaths(mounts), []string{internalData, "/mnt/usb/kindlebot"}) {
		t.Fatal(dataPaths(mounts))
	}
	if !slices.Equal(dataPaths("/dev/root / ext4 rw 0 0"), []string{internalData}) {
		t.Fatal("root-only microSD")
	}
	c := Config{Root: oldData, Token: "123:REPLACE_ME"}
	opts := []storageOption{{internalData, 14400}, {"/mnt/usb/kindlebot", 23500}}
	if suggestDataDir(c, opts[:1]) != internalData || suggestDataDir(c, opts) != opts[1].Path {
		t.Fatal("wrong recommendation")
	}
	c.Token = "42:configured"
	if suggestDataDir(c, opts) != "" {
		t.Fatal("changed a configured root")
	}
}
