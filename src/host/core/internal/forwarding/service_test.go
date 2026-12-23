package forwarding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	switch {
	case len(os.Args) > 2 && os.Args[1] == buildversion.Version:
		if os.Args[2] == "git-transfer" {
			switch os.Args[4] {
			case "stream":
				io.Copy(os.Stdout, os.Stdin)
				os.Stderr.Write([]byte("error\x00\xff"))
				os.Exit(42)
			case "signal":
				io.Copy(io.Discard, os.Stdin)
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
				os.Exit(1)
			case "close-input":
				os.Stdin.Close()
				os.Stdout.Write(bytes.Repeat([]byte("output"), forwardproto.Chunk))
				os.Exit(0)
			}
			// A supervised transfer stays alive until the worker closes its lifetime pipe.
			fmt.Println(os.Getpid())
			var b [1]byte
			os.NewFile(3, "lifetime").Read(b[:])
			os.Exit(0)
		}
		err := Run(os.Args[2], os.Args[3:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	default:
		os.Exit(m.Run())
	}
}

type socketFixture struct {
	project, state, pids string
	generation           string
	// program, when set, is a copy of the test binary that runs every helper.
	program string
}

func (fixture socketFixture) tool(input []byte, args ...string) ([]byte, error) {
	self := fixture.program
	if self == "" {
		var err error
		if self, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(self, append([]string{buildversion.Version}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	return cmd.CombinedOutput()
}

func (fixture socketFixture) mustTool(t *testing.T, input []byte, args ...string) []byte {
	t.Helper()
	output, err := fixture.tool(input, args...)
	if err != nil {
		t.Fatalf("%s: %v: %s", args[0], err, output)
	}
	return output
}

func writeFixture(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func newSocketFixture(t *testing.T) socketFixture {
	t.Helper()
	return newSocketFixtureWith(t, false)
}

func newSocketFixtureWith(t *testing.T, copyProgram bool) socketFixture {
	t.Helper()
	// Keep the test client's absolute address short even on macOS. The
	// service itself uses relative socket addresses for every installation.
	dir, err := os.MkdirTemp("/tmp", "jailbox-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	source, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	fixture := socketFixture{
		project: filepath.Join(root, "project"), state: filepath.Join(root, "state"),
		pids: filepath.Join(root, "tunnel-pids"), generation: strings.Repeat("a", 64),
	}
	for _, path := range []string{fixture.project, filepath.Join(root, "git-relay"), filepath.Join(root, "bin")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if copyProgram {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		program, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		fixture.program = filepath.Join(root, "program", "jailbox-core")
		if err := os.Mkdir(filepath.Dir(fixture.program), 0755); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, fixture.program, string(program), 0755)
	}
	writeFixture(t, filepath.Join(root, "bin", "ssh"), "#!/bin/sh\nprintf '%s\\n' \"$PPID\" \"$$\" > '"+fixture.pids+
		"'\nprintf 'ready\\n'\nexec /bin/cat >/dev/null\n", 0755)
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeFixture(t, filepath.Join(root, "git-relay", "manifest.json"), "{}", 0600)
	manifest := fixture.mustTool(t, nil, "describe", fixture.project, source, "/usr/bin/git")
	fixture.mustTool(t, manifest, "publish", fixture.project, fixture.state, "/usr/bin/git")
	t.Cleanup(func() {
		if _, err := os.Stat(fixture.state); err == nil {
			fixture.mustTool(t, nil, "retire", fixture.state)
		}
	})
	mounts, err := json.Marshal([]map[string]any{{"RW": true, "Type": "volume", "Source": root + "/home"}})
	if err != nil {
		t.Fatal(err)
	}
	fixture.mustTool(t, mounts, "start", fixture.state, fixture.generation, "/unused", "fixture")
	deadline := time.Now().Add(5 * time.Second)
	for {
		info, statErr := os.Stat(fixture.pids)
		health, checkErr := fixture.tool(nil, "check", fixture.state, fixture.generation)
		if statErr == nil && info.Size() > 0 && checkErr == nil {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(fixture.state, logFile))
			t.Fatalf("forwarding fixture did not become ready: %s%s", log, health)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fixture
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for forwarding fixture")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (fixture socketFixture) dial() (net.Conn, error) {
	conn, err := net.DialTimeout("unix", filepath.Join(fixture.state, requestSocket), time.Second)
	if err != nil {
		return nil, err
	}
	return conn, conn.SetDeadline(time.Now().Add(5 * time.Second))
}

func (fixture socketFixture) probe(t *testing.T) (byte, string) {
	t.Helper()
	conn, err := fixture.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := forwardproto.Send(conn, 'P', []byte(fixture.generation)); err != nil {
		t.Fatal(err)
	}
	reply, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
	if err != nil {
		t.Fatal(err)
	}
	return reply, string(data)
}

func TestRelayTransfer(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "forwarding")
	relay := filepath.Join(root, "git-relay")
	if err := os.Mkdir(relay, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(relay, "manifest.json"), "{}", 0600)
	saved := internalManifest("/project")
	writeRecoveryManifest(t, state, saved)
	t.Chdir(state)

	binary := bytes.Repeat([]byte("\x00\xff\n"), forwardproto.Chunk)
	for _, tc := range []struct {
		remote         string
		input, stdout  []byte
		stderr, status string
	}{
		{"stream", binary, binary, "error\x00\xff", "\x2a"},
		{"signal", nil, nil, "", "SIGKILL"},
		// Keep sending more than a pipe can hold while the helper writes its result.
		{"close-input", bytes.Repeat(binary, 12), bytes.Repeat([]byte("output"), forwardproto.Chunk), "", "\x00"},
	} {
		t.Run(tc.remote, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(5 * time.Second))
			go func() {
				defer server.Close()
				dispatch(t.Context(), server, 'R', []byte("git-upload-pack\x00"+tc.remote), saved, "")
			}()
			if kind, data, err := forwardproto.Receive(client, forwardproto.Chunk); err != nil || kind != 'S' {
				t.Fatalf("start: %q %q %v", kind, data, err)
			}
			var stdout, stderr bytes.Buffer
			input := tc.input
			for {
				kind, data, err := forwardproto.Receive(client, forwardproto.Chunk)
				if err != nil {
					t.Fatal(err)
				}
				switch kind {
				case 'C':
					n := min(len(input), forwardproto.Chunk)
					if err := forwardproto.Send(client, 'I', input[:n]); err != nil {
						t.Fatal(err)
					}
					input = input[n:]
				case 'O':
					stdout.Write(data)
				case 'E':
					stderr.Write(data)
				case 'X':
					if !bytes.Equal(stdout.Bytes(), tc.stdout) || stderr.String() != tc.stderr || string(data) != tc.status {
						t.Fatalf("got %d stdout bytes, %d stderr bytes, status %q", stdout.Len(), stderr.Len(), data)
					}
					return
				default:
					t.Fatalf("unexpected frame %q", kind)
				}
			}
		})
	}
}

func TestRejectUnsupportedRequests(t *testing.T) {
	saved := internalManifest("/project")
	for _, tc := range []struct {
		kind    byte
		payload string
	}{
		{'D', ""}, {'A', "hostname"}, {'Z', ""}, {'R', "hostname\x00origin"}, {'R', "git-upload-pack\x00origin\x00extra"},
	} {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			dispatch(t.Context(), server, tc.kind, []byte(tc.payload), saved, "")
		}()
		client.SetReadDeadline(time.Now().Add(time.Second))
		kind, msg, err := forwardproto.Receive(client, forwardproto.Chunk)
		client.Close()
		want := "unsupported Git relay request"
		if tc.kind == 'R' {
			want = "invalid Git relay request"
		}
		if err != nil || kind != 'F' || string(msg) != want {
			t.Fatalf("request %q %q: %q %q %v", tc.kind, tc.payload, kind, msg, err)
		}
	}
}

func TestTransferSignalsWithPendingInput(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	var credited atomic.Bool
	credited.Store(true)
	chunks := make(chan []byte, 1)
	done := make(chan struct{})
	var got []syscall.Signal
	go func() {
		defer close(done)
		readInput(server, chunks, &credited, func(sig syscall.Signal) error {
			got = append(got, sig)
			return nil
		})
	}()
	if err := forwardproto.Send(client, 'I', []byte("pending")); err != nil {
		t.Fatal(err)
	}
	for _, sig := range []string{"SIGINT", "SIGTERM", "SIGHUP", "SIGUSR1"} {
		if err := forwardproto.Send(client, 'G', []byte(sig)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
		if !slices.Equal(got, []syscall.Signal{unix.SIGINT, unix.SIGTERM, unix.SIGHUP}) {
			t.Fatalf("forwarded signals: %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("unsupported signal did not end the request")
	}
}

func TestRequestStartFailureKeepsService(t *testing.T) {
	fixture := newSocketFixtureWith(t, true)
	program, err := os.ReadFile(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	// Cleanups run last-in first-out, so retirement finds the program again.
	t.Cleanup(func() {
		if _, err := os.Stat(fixture.program); os.IsNotExist(err) {
			writeFixture(t, fixture.program, string(program), 0755)
		} else if err != nil {
			t.Error(err)
		}
	})
	if err := os.Remove(fixture.program); err != nil {
		t.Fatal(err)
	}
	// Worker startup fails before the service reads any request.
	conn, err := fixture.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	kind, msg, err := forwardproto.Receive(conn, forwardproto.Chunk)
	if err != nil {
		t.Fatal(err)
	}
	if kind != 'F' || string(msg) != "could not start the forwarded request" {
		t.Fatalf("start failure: %q %q", kind, msg)
	}
	writeFixture(t, fixture.program, string(program), 0755)
	if kind, msg := fixture.probe(t); kind != 'P' || len(msg) != 64 {
		t.Fatalf("probe after failure: %q %q", kind, msg)
	}
}

// processGone reports whether a process has exited. An exited process can
// linger as a zombie when nothing reaps it, which also counts as gone.
func processGone(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return unix.Kill(pid, 0) == unix.ESRCH
	}
	end := bytes.LastIndexByte(stat, ')')
	return end < 0 || end+2 >= len(stat) || stat[end+2] == 'Z'
}

// startStubbornWorker starts a group leader and a descendant that both ignore
// SIGTERM, like a worker that cannot respond in time. It returns the leader
// and the descendant's process ID.
func startStubbornWorker(t *testing.T) (*child, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "descendant")
	script := `trap "" TERM; sh -c 'trap "" TERM; echo $$ > "$1"; exec sleep 30' sh "$0" & wait`
	command := exec.Command("/bin/sh", "-c", script, pidFile)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	leader, err := startChild(command)
	if err != nil {
		t.Fatal(err)
	}
	return leader, descendantPID(t, pidFile)
}

// descendantPID waits for a test script to record its descendant's process
// ID and kills that descendant when the test ends.
func descendantPID(t *testing.T, pidFile string) int {
	t.Helper()
	var pid int
	waitFor(t, func() bool {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	})
	t.Cleanup(func() { unix.Kill(pid, unix.SIGKILL) })
	return pid
}

// Only the forced group kill stops the descendant, and shutdown succeeds
// once the killed leader is confirmed gone.
func TestForcedShutdownKillsProcessGroup(t *testing.T) {
	leader, pid := startStubbornWorker(t)
	if err := stopChildren(map[*child]bool{leader: true}); err != nil {
		t.Fatalf("forced shutdown of a killable worker: %v", err)
	}
	waitFor(t, func() bool { return processGone(pid) })
}

// A child that already exited does not turn a successful forced stop into
// a failure.
func TestForcedShutdownWithExitedChild(t *testing.T) {
	command := exec.Command("/bin/sh", "-c", "exit 0")
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	exited, err := startChild(command)
	if err != nil {
		t.Fatal(err)
	}
	<-exited.done
	leader, pid := startStubbornWorker(t)
	if err := stopChildren(map[*child]bool{exited: true, leader: true}); err != nil {
		t.Fatalf("forced shutdown with an exited child: %v", err)
	}
	waitFor(t, func() bool { return processGone(pid) })
}

// When exit cannot be watched, the child's whole group is killed before it
// is reaped, so nothing it started outlives the lost watch.
func TestUnwatchableChildKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "descendant")
	script := `sh -c 'echo $$ > "$1"; exec sleep 30' sh "$0" & wait`
	command := exec.Command("/bin/sh", "-c", script, pidFile)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	pid := descendantPID(t, pidFile)
	unwatched := &child{process: command.Process, done: make(chan struct{})}
	go unwatched.finish(command, errors.New("exit watch failed"))
	<-unwatched.done
	waitFor(t, func() bool { return processGone(pid) })
}

func TestSocketHealthAndCancellation(t *testing.T) {
	for _, cause := range []string{"disconnect", "retire", "service death", "ssh death"} {
		t.Run(cause, func(t *testing.T) {
			fixture := newSocketFixture(t)
			if _, err := fixture.tool(nil, "check", fixture.state, strings.Repeat("b", 64)); err == nil {
				t.Fatal("different generation accepted")
			}
			health := strings.Fields(string(fixture.mustTool(t, nil, "check", fixture.state, fixture.generation)))
			for _, challenge := range []string{health[0], strings.Repeat("b", 64)} {
				conn, err := fixture.dial()
				if err != nil {
					t.Fatal(err)
				}
				if err := forwardproto.Send(conn, 'P', []byte(challenge)); err != nil {
					conn.Close()
					t.Fatal(err)
				}
				kind, proof, err := forwardproto.Receive(conn, 64)
				conn.Close()
				if err != nil || kind != 'P' || ((string(proof) == health[1]) != (challenge == health[0])) {
					t.Fatalf("generation challenge: %c, %q, %v", kind, proof, err)
				}
			}
			conn, err := fixture.dial()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := forwardproto.Send(conn, 'R', []byte("git-upload-pack\x00origin")); err != nil {
				t.Fatal(err)
			}
			var descendant int
			for descendant == 0 {
				kind, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
				if err != nil {
					t.Fatal(err)
				}
				if kind == 'O' {
					descendant, err = strconv.Atoi(strings.TrimSpace(string(data)))
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if cause == "disconnect" {
				conn.Close()
			} else if cause == "retire" {
				fixture.mustTool(t, nil, "retire", fixture.state)
				if _, err := os.Stat(fixture.state); !os.IsNotExist(err) {
					t.Fatalf("state not retired: %v", err)
				}
			} else {
				data, err := os.ReadFile(fixture.pids)
				if err != nil {
					t.Fatal(err)
				}
				daemon, ssh := 0, 0
				if _, err := fmt.Sscan(string(data), &daemon, &ssh); err != nil {
					t.Fatal(err)
				}
				if cause == "service death" {
					err = syscall.Kill(daemon, syscall.SIGKILL)
				} else {
					err = syscall.Kill(ssh, syscall.SIGTERM)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if cause != "disconnect" {
				for {
					kind, _, err := forwardproto.Receive(conn, forwardproto.Chunk)
					if kind == 'X' {
						t.Fatal("interruption reported as a command exit")
					}
					if err != nil {
						if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
							t.Fatal("interrupted connection did not close")
						}
						break
					}
				}
				waitFor(t, func() bool {
					_, err := fixture.tool(nil, "check", fixture.state, fixture.generation)
					return err != nil
				})
			}
			waitFor(t, func() bool {
				status, err := exec.Command("ps", "-p", strconv.Itoa(descendant), "-o", "stat=").Output()
				return err != nil || strings.HasPrefix(strings.TrimSpace(string(status)), "Z")
			})
		})
	}
}

func TestRefuseProjectSSH(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := t.TempDir()
	if err := os.MkdirAll(filepath.Join(install, "container/runtime/bin"), 0755); err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(project, "ssh")
	writeFixture(t, ssh, "#!/bin/sh\nexit 1\n", 0755)
	outside := t.TempDir()
	if err := os.Symlink(ssh, filepath.Join(outside, "ssh")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{project, outside} {
		t.Setenv("PATH", dir)
		if _, err := prepare(project, install, "/usr/bin/git"); err == nil || !strings.Contains(err.Error(), "ssh resolves inside the project tree") {
			t.Fatalf("PATH=%s: %v", dir, err)
		}
	}
}

func TestForwardingRuntimeLocations(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(root, "install")
	project := filepath.Join(root, "project")
	runtime := filepath.Join(project, "runtime")
	for _, directory := range []string{filepath.Join(install, "container"), filepath.Join(runtime, "bin")} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(runtime, filepath.Join(install, "container", "runtime")); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(project, install, "/usr/bin/git"); err == nil || !strings.Contains(err.Error(), "outside the forwarded project") {
		t.Fatalf("project-writable runtime: %v", err)
	}
	saved := manifest{RuntimePaths: [][]byte{[]byte(runtime)}}
	if err := saved.checkStorage(project); err == nil || !strings.Contains(err.Error(), "container-writable mount") {
		t.Fatalf("mount-writable runtime: %v", err)
	}
}

// Podman on macOS reports volume paths inside its virtual machine, which need
// not exist on the host. Storage checks resolve the existing host prefix,
// including symlinks, keep the rest of the path, and refuse a dangling link.
func TestMountSourceOutsideHost(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	tail := filepath.Join("machine", "volumes", "home", "_data")
	if got, err := resolveMountSource(filepath.Join(link, tail)); err != nil || got != filepath.Join(root, tail) {
		t.Fatalf("virtual machine path: %q, %v", got, err)
	}
	saved := manifest{SSH: []byte("/bin/sh"),
		RuntimePaths: [][]byte{[]byte(filepath.Join(root, "machine", "bin", "tool"))}}
	if err := saved.checkStorage(filepath.Join(link, tail)); err != nil {
		t.Fatalf("virtual machine volume without host programs: %v", err)
	}
	// Only the resolved symlink shows that this missing directory covers the program.
	if err := saved.checkStorage(filepath.Join(link, "machine")); err == nil || !strings.Contains(err.Error(), "container-writable mount") {
		t.Fatalf("host program under a resolved virtual machine path: %v", err)
	}
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(root, "missing"), dangling); err != nil {
		t.Fatal(err)
	}
	if err := saved.checkStorage(filepath.Join(dangling, "_data")); err == nil || !strings.Contains(err.Error(), "could not resolve") {
		t.Fatalf("dangling link in a mount source: %v", err)
	}
}

func TestRelayDisabledInCurrentForwardingLaunch(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- relayRequest(context.Background(), server, nil, manifest{})
	}()
	kind, msg, err := forwardproto.Receive(client, forwardproto.Chunk)
	if err != nil || kind != 'F' || string(msg) != "the Git relay is not active for this sandbox" {
		t.Fatalf("disabled relay response: %q, %q, %v", kind, msg, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestForwardingProofOutput(t *testing.T) {
	expected := strings.Repeat("c", 64)
	for _, tc := range []struct {
		command string
		ok      bool
	}{
		{`printf '%s\n' "$1"`, true},
		{`printf '%s\n' "$1"; exit 1`, false},
		{`printf '%s\n' "$1"; printf '%0100000d' 0`, false},
		{`printf 'wrong\n'`, false},
	} {
		cmd := exec.Command("sh", "-c", tc.command, "sh", expected)
		if verifyProof(cmd, expected) != tc.ok {
			t.Errorf("unexpected proof result for %q", tc.command)
		}
	}
}
