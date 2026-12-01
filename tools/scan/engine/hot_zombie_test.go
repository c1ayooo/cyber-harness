package engine

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	zombiecore "github.com/chainreactors/zombie/core"
)

// 4zrcin docs/rules.md and ticket 37-06. zombie keeps its own copy of both rule
// kinds: the fingerprint engine it recognises services with and the
// info.zombie templates it turns into brute plugins, both rebuilt from the
// resource bytes on every call. These tests pin that what the running sdk
// engines hold now reaches the next zombie call — the path the model's
// `zombie` command takes through zombiecore.RunWithArgs.

// fakeFTP is the service a fingerprint has to recognise: it greets like an FTP
// server and records the commands a plugin sends, so a test can tell "zombie
// recognised the service and tried to log in" from "zombie reported nothing".
type fakeFTP struct {
	listener net.Listener
	port     string
	marker   string

	mu   sync.Mutex
	data []string
}

func newFakeFTP(t *testing.T, marker string) *fakeFTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeFTP{listener: listener, port: port, marker: marker}
	t.Cleanup(func() { _ = listener.Close() })
	go fake.serve()
	return fake
}

func (f *fakeFTP) serve() {
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakeFTP) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	fmt.Fprintf(conn, "220 %s ready\r\n", f.marker)
	buf := make([]byte, 1024)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			payload := string(buf[:n])
			f.mu.Lock()
			f.data = append(f.data, payload)
			f.mu.Unlock()
			upper := strings.ToUpper(payload)
			switch {
			case strings.Contains(upper, "USER"):
				fmt.Fprint(conn, "331 need password\r\n")
			case strings.Contains(upper, "PASS"):
				fmt.Fprint(conn, "530 login incorrect\r\n")
			default:
				fmt.Fprint(conn, "500 unknown command\r\n")
			}
		}
		if err != nil {
			return
		}
	}
}

// saw reports whether a plugin sent one verb. The probe may arrive without a
// newline, so the payload is matched as bytes, not lines.
func (f *fakeFTP) saw(verb string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, payload := range f.data {
		for _, field := range strings.Fields(strings.ToUpper(payload)) {
			if field == verb {
				return true
			}
		}
	}
	return false
}

func (f *fakeFTP) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.data...)
}

func (f *fakeFTP) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data = nil
}

// zombieSocketFinger covers a service on one port: the name is the service
// name, because zombie's strict check matches the finger against it. zombie
// probes at level 1, which sends the finger-level send_data and matches the
// answer, so the finger has to carry one.
func zombieSocketFinger(name, port, marker string) string {
	return "- name: " + name + "\n  protocol: tcp\n  default_port: [\"" + port + "\"]\n  send_data: \"HELLO\"\n  rule:\n    - regexps:\n        body:\n          - " + marker + "\n"
}

// zombiePoc is a template zombie turns into a brute plugin for one service.
func zombiePoc(id, service string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n  zombie: " + service + "\nhttp:\n  - method: GET\n    path:\n      - \"{{BaseURL}}/\"\n    matchers:\n      - type: status\n        status:\n          - 200\n"
}

// runZombie runs the pseudo-command path: the same zombiecore.RunWithArgs the
// `zombie` tool calls, with the null output file the tool appends so the
// worker results have a consumer.
func runZombie(t *testing.T, args ...string) string {
	t.Helper()
	args = append(append([]string(nil), args...), "--file", os.DevNull)
	var buf bytes.Buffer
	if err := zombiecore.RunWithArgs(context.Background(), args, zombiecore.RunOptions{Output: &buf}); err != nil {
		t.Logf("zombie %v: %v", args, err)
	}
	return buf.String()
}

// ftpBruteArgs points one brute run at the fake server through the fingerprint
// gate (--strict), so a plugin command means the service was recognised.
func ftpBruteArgs(fake *fakeFTP) []string {
	return []string{
		"-i", "127.0.0.1:" + fake.port,
		"-s", "ftp",
		"--strict", "--no-honeypot",
		"-u", "zombie", "-p", "zombie",
		"--timeout", "2", "--concurrency", "1", "-q",
	}
}

// A fingerprint added to the running fingers engine is what the next zombie
// call recognises a service with: the added, the rewritten (a second change)
// and the removed set each take effect on the call after it.
func TestHotFingerIsUsedByTheNextZombieServiceCheck(t *testing.T) {
	set := hotSet(t)
	if set.Zombie == nil {
		t.Fatal("the zombie engine is not available")
	}
	first := newFakeFTP(t, "zombie-brick-ftp-one")
	face := zombieSocketFinger("ftp", first.port, "zombie-brick-ftp-one")
	if err := set.Fingers.AddFingersFile(hotRuleFile(t, face)); err != nil {
		t.Fatalf("AddFingersFile: %v", err)
	}
	if err := set.Fingers.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	runZombie(t, ftpBruteArgs(first)...)
	if !first.saw("USER") {
		t.Fatalf("the zombie call did not recognise the added fingerprint; commands: %v", first.received())
	}

	// Second change: rewrite the fingerprint onto another port.
	second := newFakeFTP(t, "zombie-brick-ftp-two")
	if err := set.Fingers.RemoveFingers("ftp"); err != nil {
		t.Fatalf("RemoveFingers: %v", err)
	}
	if err := set.Fingers.AddFingersFile(hotRuleFile(t, zombieSocketFinger("ftp", second.port, "zombie-brick-ftp-two"))); err != nil {
		t.Fatalf("AddFingersFile: %v", err)
	}
	if err := set.Fingers.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	runZombie(t, ftpBruteArgs(second)...)
	if !second.saw("USER") {
		t.Fatalf("the zombie call did not recognise the rewritten fingerprint; commands: %v", second.received())
	}

	// Removal: the next call must not recognise the service through it.
	if err := set.Fingers.RemoveFingers("ftp"); err != nil {
		t.Fatalf("RemoveFingers: %v", err)
	}
	if err := set.Fingers.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	second.reset()
	runZombie(t, ftpBruteArgs(second)...)
	if second.saw("USER") {
		t.Fatalf("the zombie call still recognised the removed fingerprint; commands: %v", second.received())
	}
}

// An info.zombie template added to the running neutron engine becomes a zombie
// service on the next call; a second add is listed too, and a removed one goes
// away.
func TestHotZombieTemplateIsListedByTheNextZombieCall(t *testing.T) {
	set := hotSet(t)
	if set.Zombie == nil {
		t.Fatal("the zombie engine is not available")
	}
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, zombiePoc("zombie-brick-one", "zombie-brick-svc-one"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	if listing := runZombie(t, "-l"); !strings.Contains(listing, "zombie-brick-svc-one") {
		t.Fatalf("the zombie call does not list the added service; listing:\n%s", listing)
	}

	// Second change: another template becomes another service.
	if err := set.Neutron.AddPocsFile(hotRuleFile(t, zombiePoc("zombie-brick-two", "zombie-brick-svc-two"))); err != nil {
		t.Fatalf("AddPocsFile: %v", err)
	}
	listing := runZombie(t, "-l")
	if !strings.Contains(listing, "zombie-brick-svc-two") {
		t.Fatalf("the zombie call does not list the second service; listing:\n%s", listing)
	}

	// Removal: the service goes away on the next call.
	if err := set.Neutron.RemovePocs("zombie-brick-one"); err != nil {
		t.Fatalf("RemovePocs: %v", err)
	}
	listing = runZombie(t, "-l")
	if strings.Contains(listing, "zombie-brick-svc-one") {
		t.Fatalf("the zombie call still lists the removed service; listing:\n%s", listing)
	}
	if !strings.Contains(listing, "zombie-brick-svc-two") {
		t.Fatalf("the zombie call dropped the service that is still loaded; listing:\n%s", listing)
	}
}
