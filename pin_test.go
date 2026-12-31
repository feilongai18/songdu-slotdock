package main

import (
	"context"
	"github.com/Feilong18AI/songdu-slotdock/internal/outbound"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Test the registry boundary without a real registry account. The local Docker
// executable is replaced only inside this test process and never talks to a daemon.
func TestC04RejectRetaggedImage(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "docker")
	script := `#!/bin/sh
case "$1" in
 image)
  case "$5" in
   sha256:*) exit 1 ;;
  esac
  echo "sha256:2222222222222222222222222222222222222222222222222222222222222222"
  ;;
 --config)
  [ "$3" = "pull" ] && [ -f "$2/config.json" ] || exit 2
  echo "$2" > "$SD_PULL_PROOF"
  ;;
 *) echo "unexpected docker side effect" >> "$SD_PULL_PROOF";exit 4;;
esac`
	if e := os.WriteFile(tool, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	log := filepath.Join(dir, "log")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SD_PULL_PROOF", log)
	j := Job{Op: "deploy", Instance: Item{ID: random(12)}, Template: Item{Image: "registry.example.org/service:1", Digest: "sha256:" + strings.Repeat("1", 64)}, Registry: "registry.example.org", RegistrySecret: random(24), Username: "service"}
	_, e := (&engine{}).start(context.Background(), j, outbound.Proxy{})
	if e == nil || !strings.Contains(e.Error(), "摘要") {
		t.Fatal("did not stop at digest mismatch", e)
	}
	raw, e := os.ReadFile(log)
	if e != nil || strings.Contains(string(raw), "unexpected") {
		t.Fatal("wrong image flow")
	}
	if _, e = os.Stat(strings.TrimSpace(string(raw))); !os.IsNotExist(e) {
		t.Fatal("temporary credential config retained")
	}
}
func TestNonReplicableCredentials(t *testing.T) {
	s := testCenter(t, true)
	i, _, _ := s.get("lab-instance-5")
	i.Mask = "•••• 1234"
	i.Auth = "api"
	i.Status = "ready"
	i.Verified = true
	original := random(18)
	secret := Secrets{Upstream: original, Hash: hash("account:" + original)}
	if err := s.save(i, secret); err != nil {
		t.Fatal(err)
	}
	c := Change{Action: "rekey", Item: Item{ID: i.ID}, Secret: Secrets{Upstream: random(24)}, Confirm: true}
	if request(s, "/console/change", "POST", pack(c), "", "").Code != 409 {
		t.Fatal("mask not checked")
	}
	c.Expected = i.Mask
	v := waitTask(t, s, request(s, "/console/change", "POST", pack(c), "", ""), "ok")
	_, b, e := s.get(i.ID)
	if e != nil || b.Upstream != c.Secret.Upstream || v.Mask == i.Mask {
		t.Fatal("rotation")
	}
	v = waitTask(t, s, postOp(s, "rollback", Item{ID: i.ID, Previous: v.Previous}), "ok")
	_, b, e = s.get(i.ID)
	if e != nil || b.Upstream != c.Secret.Upstream || v.ID != i.ID {
		t.Fatal("credential changed at rollback")
	}
	if v.Mask != mask(b.Upstream) {
		t.Fatal("stale mask after rollback")
	}
}
