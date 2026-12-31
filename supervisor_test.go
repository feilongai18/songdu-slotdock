package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Run the actual supervisor and agent with a controlled info-only Docker stub.
// No binaries are fetched by the remote management service.
func TestAgentUpgrade(t *testing.T) {
	exe := os.Getenv("SD_SUPERVISOR")
	if exe == "" {
		t.Skip("requires built controller")
	}
	exe, e := filepath.Abs(exe)
	if e != nil {
		t.Fatal(e)
	}
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("rollback_%t", failed), func(t *testing.T) {
			dir := t.TempDir()
			stub := "#!/bin/sh\ncase \"$1\" in\ninfo) echo 'arm64 2 1073741824' ;;\nimage) exit 0 ;;\n*) exit 9 ;;\nesac\n"
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			candidate := exe
			if failed {
				candidate = filepath.Join(dir, "candidate")
				if e = os.WriteFile(candidate, []byte("#!/bin/sh\nif [ \"$1\" = protocol ]; then echo slotdock-node-v1; exit 0; fi\nexit 1\n"), 0700); e != nil {
					t.Fatal(e)
				}
			}
			sum, e := fileSHA(candidate)
			if e != nil {
				t.Fatal(e)
			}
			s := testCenter(t, false)
			srv := httptest.NewServer(s.routes())
			defer srv.Close()
			node, sec, token, err := s.makeItem(Change{Item: Item{Name: "supervised", Kind: "nodes"}})
			if err != nil {
				t.Fatal(err)
			}
			if s.save(node, sec) != nil {
				t.Fatal("node")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
			defer cancel()
			cmd := exec.Command(exe, "supervise-agent", "--data", dir, "--center", srv.URL, "--relay", candidate, "--candidate", candidate, "--sha256", sum)
			cmd.Env = append(os.Environ(), "PATH="+dir+":/usr/bin:/bin", "SLOTDOCK_JOIN="+token)
			if e = cmd.Start(); e != nil {
				t.Fatal(e)
			}
			defer func() { cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() }()
			for ctx.Err() == nil {
				time.Sleep(150 * time.Millisecond)
				s.mu.Lock()
				n, b, err := s.get(node.ID)
				if err != nil {
					s.mu.Unlock()
					t.Fatal(err)
				}
				if n.Status == "pending" {
					n.Status = "online"
					s.save(n, b)
				}
				if n.Status == "online" && n.Offer != "" && s.hasChannel(n) {
					n.Status = "maintenance"
					s.save(n, b)
					if e = s.scheduleAgentUpgrade(&n, Change{Expected: sum, Confirm: true}); e != nil {
						s.mu.Unlock()
						t.Fatal(e)
					}
					s.save(n, b)
				}
				s.mu.Unlock()
				if n.Status == "locked" && slicesStatus(n.Stage, "升级成功", "已回退") {
					if (n.Stage == "已回退") != failed {
						t.Fatalf("wrong result %s", n.Stage)
					}
					t.Log(n.Stage)
					return
				}
			}
			t.Fatal("no release acknowledgement")
		})
	}
}
