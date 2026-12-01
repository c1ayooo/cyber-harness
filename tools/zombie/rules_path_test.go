package zombie

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chainreactors/cyber/core/telemetry"
	coretool "github.com/chainreactors/cyber/core/tool"
)

// ftpTarget is a fake FTP service: it records the password of every login
// attempt so a test can tell which rule generated it.
type ftpTarget struct {
	listener net.Listener
	port     string

	mu        sync.Mutex
	passwords []string
}

func newFTPTarget(t *testing.T) *ftpTarget {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	target := &ftpTarget{listener: listener, port: port}
	t.Cleanup(func() { _ = listener.Close() })
	go target.serve()
	return target
}

func (f *ftpTarget) serve() {
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *ftpTarget) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	fmt.Fprint(conn, "220 zombie-tool-target ready\r\n")
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "USER":
			fmt.Fprint(conn, "331 need password\r\n")
		case "PASS":
			if len(fields) > 1 {
				f.mu.Lock()
				f.passwords = append(f.passwords, fields[1])
				f.mu.Unlock()
			}
			fmt.Fprint(conn, "530 login incorrect\r\n")
		case "QUIT":
			fmt.Fprint(conn, "221 bye\r\n")
			return
		default:
			fmt.Fprint(conn, "500 unknown command\r\n")
		}
	}
}

func (f *ftpTarget) sawPassword(value string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, password := range f.passwords {
		if password == value {
			return true
		}
	}
	return false
}

// runZombieCommand runs the pseudo-command the way the engine invokes it: the
// session work directory is execution.Dir and the tool appends the null
// output file.
func runZombieCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	var output bytes.Buffer
	cmd := New(nil).WithLogger(telemetry.NewLogger(telemetry.LogConfig{Output: &output}))
	_, err := cmd.Run(context.Background(), &coretool.Execution{
		Dir:    dir,
		Args:   append(append([]string(nil), args...), "--file", os.DevNull),
		Stdout: &output,
		Stderr: &output,
	})
	if err != nil {
		t.Fatalf("Run() error = %v; output:\n%s", err, output.String())
	}
	return output.String()
}

func ftpCommandArgs(fake *ftpTarget, extra ...string) []string {
	args := []string{"-i", "127.0.0.1:" + fake.port, "-s", "ftp", "--no-honeypot", "--timeout", "2", "--concurrency", "1", "-q"}
	return append(args, extra...)
}

// A relative --pwdrule is a path in the session work directory, so the file
// written there is what the run applies.
func TestRuleFileFlagResolvesAgainstTheSessionWorkdir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rules.rule"), []byte("u\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := newFTPTarget(t)
	runZombieCommand(t, dir, ftpCommandArgs(fake, "-u", "zombie", "-p", "bricksecret", "--pwdrule", "./rules.rule")...)
	if !fake.sawPassword("BRICKSECRET") {
		t.Fatalf("the rule file in the session directory was not applied; passwords: %v", fake.passwords)
	}
}

// A --pwdrule that names a preset rule is not a path: the name must survive
// the per-turn path resolution and resolve through the library's rule table.
func TestRuleNameFlagIsNotRewrittenToAPath(t *testing.T) {
	fake := newFTPTarget(t)
	runZombieCommand(t, t.TempDir(), ftpCommandArgs(fake, "-u", "zombie", "-p", "bricksecret", "--pwdrule", "weakpass")...)
	if !fake.sawPassword("BRICKSECRET") {
		t.Fatalf("the preset rule name was not applied; passwords: %v", fake.passwords)
	}
}
