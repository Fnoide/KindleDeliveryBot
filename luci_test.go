package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func luciFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	data, e := os.ReadFile("config.example.json")
	must(t, e)
	c, e := parseConfig(data)
	must(t, e)
	c.Token = "42:SecretToken"
	c.Users = []int64{9999999999}
	c.Root = dir
	c.ToolDir = dir
	data, e = json.Marshal(c)
	must(t, e)
	must(t, os.WriteFile(file, data, 0600))
	return file
}
func rpcTest(t *testing.T, file, method string, req rpcRequest) Params {
	t.Helper()
	data, e := json.Marshal(req)
	must(t, e)
	var buf bytes.Buffer
	must(t, serveRPC(t.Context(), file, "call", method, bytes.NewReader(data), &buf))
	for _, secret := range []string{"SecretToken", "PrivatePassword", "NewSecret"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatal("secret returned by RPC")
		}
	}
	var result Params
	must(t, json.Unmarshal(buf.Bytes(), &result))
	return result
}
func TestLuCIContract(t *testing.T) {
	var buf bytes.Buffer
	must(t, serveRPC(t.Context(), "", "list", "", nil, &buf))
	var methods map[string]Params
	must(t, json.Unmarshal(buf.Bytes(), &methods))
	if len(methods) != 5 || methods["setup"]["action"] != "" || methods["save"]["settings"] != "" || methods["control"]["action"] != "" {
		t.Fatal(methods)
	}
	type permissions struct {
		UBus map[string][]string `json:"ubus"`
	}
	var acl map[string]struct{ Read, Write permissions }
	data, e := os.ReadFile("openwrt/luci/acl.json")
	must(t, e)
	must(t, json.Unmarshal(data, &acl))
	app := acl["luci-app-kindlebot"]
	for group, ops := range map[string]permissions{"read": app.Read, "write": app.Write} {
		for _, op := range ops.UBus["kindlebot"] {
			if _, ok := methods[op]; !ok || (group == "read" && op != "get" && op != "status") {
				t.Fatal(group, op)
			}
			delete(methods, op)
		}
	}
	if len(methods) != 0 {
		t.Fatal(methods)
	}
	for _, action := range []string{"reload", "start; reboot", "running", "/bin/sh"} {
		if rpcTest(t, "", "control", rpcRequest{Action: action})["error"] == nil {
			t.Fatal("accepted invalid command")
		}
	}
}
func TestLuCISave(t *testing.T) {
	file := luciFile(t)
	current := rpcTest(t, file, "get", rpcRequest{})
	if current["has_token"] != true {
		t.Fatal(current)
	}
	c, e := parseConfig([]byte(current["settings"].(string)))
	must(t, e)
	if c.Token != "" {
		t.Fatal("secrets visible")
	}
	c.ToolDir = "/tmp/forbidden"
	c.Workers = 2
	raw, e := json.Marshal(c)
	must(t, e)
	req := rpcRequest{Settings: string(raw), Revision: current["revision"].(string)}
	saved := rpcTest(t, file, "save", req)
	if saved["error"] != nil {
		t.Fatal(saved)
	}
	got, e := readConfig(file, true)
	must(t, e)
	if got.ToolDir != filepath.Dir(file) || got.Token != "42:SecretToken" || got.Workers != 2 || got.Users[0] != 9999999999 {
		t.Fatal("round trip failed")
	}
	st, e := os.Stat(file)
	must(t, e)
	if runtime.GOOS == "linux" && st.Mode().Perm() != 0600 {
		t.Fatal(st.Mode())
	}
	if rpcTest(t, file, "save", req)["error"] == nil {
		t.Fatal("stale edit accepted")
	}

	c.Token = "123:NewSecret"
	raw, e = json.Marshal(c)
	must(t, e)
	if r := rpcTest(t, file, "save", rpcRequest{Settings: string(raw), Revision: saved["revision"].(string)}); r["error"] != nil {
		t.Fatal(r)
	}
	got, e = readConfig(file, true)
	must(t, e)
	if got.Token != "123:NewSecret" {
		t.Fatal("secret change failed")
	}
}
func TestLuCIRejectInvalid(t *testing.T) {
	file := luciFile(t)
	original, e := os.ReadFile(file)
	must(t, e)
	current := rpcTest(t, file, "get", rpcRequest{})
	for _, modify := range []func(*Config){
		func(c *Config) { c.Nice = 21 },
		func(c *Config) { c.Targets = map[string]Dest{"bad": {Account: "../file"}} },
		func(c *Config) { c.Image = "--privileged" },
	} {
		c, e := parseConfig([]byte(current["settings"].(string)))
		must(t, e)
		modify(&c)
		raw, e := json.Marshal(c)
		must(t, e)
		if rpcTest(t, file, "save", rpcRequest{Settings: string(raw), Revision: current["revision"].(string)})["error"] == nil {
			t.Fatal("invalid configuration saved")
		}
		after, e := os.ReadFile(file)
		must(t, e)
		if !bytes.Equal(original, after) {
			t.Fatal("config modified")
		}
	}
}
