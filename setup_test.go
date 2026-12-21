package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

func TestSaveBeforePairing(t *testing.T) {
	file := luciFile(t)
	current := rpcTest(t, file, "get", rpcRequest{})
	c, err := parseConfig([]byte(current["settings"].(string)))
	must(t, err)
	d := c.Devices["pw12"]
	d.Known = filepath.Join(filepath.Dir(file), "missing")
	c.Devices["pw12"] = d
	raw, err := json.Marshal(c)
	must(t, err)
	saved := rpcTest(t, file, "save", rpcRequest{Settings: string(raw), Revision: current["revision"].(string)})
	if saved["error"] != nil {
		t.Fatal(saved)
	}
	if _, err = loadConfig(file); err == nil || !strings.Contains(err.Error(), "Подключить Kindle") {
		t.Fatal(err)
	}
	if _, err = os.Stat(d.Known); !os.IsNotExist(err) {
		t.Fatal("created fake trust file")
	}
	if err = checkDataDir(filepath.Join(filepath.Dir(file), "arbitrary"), true); err == nil {
		t.Fatal("allowed arbitrary mkdir")
	}
}

func TestKeyPairing(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("OpenSSH not installed")
	}
	file := luciFile(t)
	dir := filepath.Join(filepath.Dir(file), "keys")
	p := pairing{ID: "pw12", Host: "192.168.1.52", Port: 2222, User: "root"}
	req := rpcRequest{Action: "key", Settings: `{"id":"pw12"}`}
	res := rpcTest(t, file, "setup", req)
	if res["error"] != nil {
		t.Fatal(res)
	}
	pub := res["public_key"].(string)
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || strings.Contains(pub, "PRIVATE") {
		t.Fatal("invalid public key")
	}
	before, err := os.ReadFile(filepath.Join(dir, p.ID))
	must(t, err)
	if rpcTest(t, file, "setup", req)["public_key"] != pub {
		t.Fatal("key changed")
	}
	after, err := os.ReadFile(filepath.Join(dir, p.ID))
	must(t, err)
	if string(before) != string(after) {
		t.Fatal("private key overwritten")
	}
	for _, bad := range []string{"../bad", "known_hosts", "-x/", "bad id", ""} {
		if _, err := pairDevice(t.Context(), dir, "key", pairing{ID: bad}); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := pairDevice(t.Context(), dir, "test", p); err == nil {
		t.Fatal("test accepted unpaired reader")
	}
	addr := "[192.168.1.52]:2222"
	scan := addr + " " + strings.TrimSuffix(pub, " kindlebot") + "\n"
	known := filepath.Join(dir, "known_hosts")
	pin := func(action, fp string) (Params, error) { return pinHost(t.Context(), known, addr, scan, action, fp) }
	result, err := pin("probe", "")
	must(t, err)
	fp := result["fingerprint"].(string)
	output, err := exec.Command("ssh-keygen", "-lf", filepath.Join(dir, "pw12.pub")).Output()
	must(t, err)
	if !strings.Contains(string(output), fp) {
		t.Fatal("wrong fingerprint")
	}
	if _, err = pin("trust", "wrong"); err == nil {
		t.Fatal("accepted wrong fingerprint")
	}
	if _, err = os.Stat(known); !os.IsNotExist(err) {
		t.Fatal("trusted without confirmation")
	}
	original := "other " + strings.TrimSuffix(pub, " kindlebot")
	must(t, os.WriteFile(known, []byte(original), 0600))
	_, err = pin("trust", fp)
	must(t, err)
	result, err = pin("probe", "")
	must(t, err)
	if result["trusted"] != true {
		t.Fatal("not recognized")
	}
	_, err = pin("trust", fp)
	must(t, err)
	second, err := prepareIdentity(t.Context(), filepath.Join(dir, "pw2"))
	must(t, err)
	scan = addr + " " + strings.TrimSuffix(second, " kindlebot")
	if _, err = pin("probe", ""); err == nil || !strings.Contains(err.Error(), "изменился") {
		t.Fatal("changed host key accepted", err)
	}
	data, err := os.ReadFile(known)
	must(t, err)
	if string(data) != original+"\n"+addr+" "+strings.TrimSuffix(pub, " kindlebot")+"\n" {
		t.Fatal("duplicate or lost trust entry")
	}
}
