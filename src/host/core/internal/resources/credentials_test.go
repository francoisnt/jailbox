package resources

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/podmantest"
	"golang.org/x/sys/unix"
)

func credentialSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files[path] = info.Mode().String()
		if info.Mode().IsRegular() {
			data, e := os.ReadFile(path)
			files[path] += string(data)
			return e
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCredentialDamage(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := credentials{dir + "/state", "box", "50222", "jailbox", ""}
	o := New(nil, (*exec.Cmd).Run, io.Discard)
	root := s.root()
	check := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(t, o.create(t.Context(), s))
	pristine := credentialSnapshot(t, root)
	check(t, o.validate(t.Context(), s, root))
	if o.create(t.Context(), s) == nil || !reflect.DeepEqual(pristine, credentialSnapshot(t, root)) {
		t.Fatal("existing credentials modified")
	}
	check(t, os.Rename(root, dir+"/original"))
	copyFile := func(t *testing.T, to, from string) {
		data, e := os.ReadFile(root + from)
		check(t, e)
		check(t, os.WriteFile(root+to, data, 0600))
	}
	for _, damage := range []string{"missing", "symlink", "directory", "fifo", "mode", "server pair", "client pair", "public nul", "authorization", "pin", "config", "parent mode", "parent link"} {
		t.Run(damage, func(t *testing.T) {
			check(t, os.CopyFS(root, os.DirFS(dir+"/original")))
			for path := range pristine {
				info, err := os.Stat(dir + "/original" + strings.TrimPrefix(path, root))
				check(t, err)
				check(t, os.Chmod(path, info.Mode().Perm()))
			}
			key := root + "/key"
			switch damage {
			case "missing", "symlink", "directory", "fifo":
				check(t, os.Remove(key))
				switch damage {
				case "symlink":
					check(t, os.Symlink(dir+"/original/key", key))
				case "directory":
					check(t, os.Mkdir(key, 0700))
				case "fifo":
					check(t, unix.Mkfifo(key, 0600))
				}
			case "mode":
				check(t, os.Chmod(key, 0644))
			case "server pair":
				copyFile(t, serverKey+".pub", "/key.pub")
			case "client pair":
				copyFile(t, "/key.pub", serverKey+".pub")
			case "public nul":
				data, err := os.ReadFile(root + serverKey + ".pub")
				check(t, err)
				check(t, os.WriteFile(root+serverKey+".pub", append(data, 0), 0644))
			case "authorization":
				check(t, os.WriteFile(root+"/server/authorized_keys", []byte("changed"), 0600))
			case "pin":
				check(t, os.WriteFile(root+"/known_hosts", []byte("changed"), 0600))
			case "config":
				check(t, os.WriteFile(root+"/ssh_config", []byte("StrictHostKeyChecking no"), 0600))
			case "parent mode":
				check(t, os.Chmod(root+"/server", 0777))
			case "parent link":
				check(t, os.RemoveAll(root+"/server"))
				check(t, os.Symlink(dir+"/original/server", root+"/server"))
			}
			before := credentialSnapshot(t, root)
			if err := o.validate(t.Context(), s, root); err == nil || !strings.Contains(err.Error(), "SSH generation") {
				t.Error(err)
			}
			if !reflect.DeepEqual(before, credentialSnapshot(t, root)) {
				t.Error("refusal changed credentials")
			}
			check(t, stateOperation("ssh-remove", s.dir))
		})
	}
	writeFixture(t, s.dir+"/gitconfig", "keep", 0600)
	check(t, o.create(t.Context(), s))
	if reflect.DeepEqual(pristine, credentialSnapshot(t, root)) {
		t.Fatal("reused old keys")
	}
	check(t, os.Mkdir(s.dir+"/.ssh-generation.interrupted", 0700))
	check(t, os.Rename(s.dir, dir+"/saved"))
	check(t, os.Symlink(dir+"/saved", s.dir))
	for _, path := range []string{s.dir, s.dir + "/../other"} {
		if err := stateOperation("ssh-remove", path); err == nil || !strings.Contains(err.Error(), "SSH state path '"+s.dir+"' is a symlink") || strings.Contains(err.Error(), "jailbox stop") {
			t.Fatal(err)
		}
	}
	check(t, os.Remove(s.dir))
	check(t, os.Rename(dir+"/saved", s.dir))
	check(t, o.validate(t.Context(), s, root))
	check(t, os.RemoveAll(root))
	if stateOperation("ssh-absent", s.dir) == nil {
		t.Fatal("ignored interrupted staging")
	}
	check(t, stateOperation("ssh-remove", s.dir))
	check(t, stateOperation("ssh-remove", s.dir))
	check(t, stateOperation("ssh-absent", s.dir))
	if !matches(s.dir+"/gitconfig", "keep") {
		t.Fatal("lost unrelated content")
	}
}

func TestResumeReceipt(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := credentials{dir + "/state", "box", "50222", "jailbox", ""}
	id, other := strings.Repeat("1", 64), strings.Repeat("2", 64)
	live := id
	o := New(podmantest.Engine{Run: func(args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "container inspect box" {
			t.Fatal(args)
		}
		return []byte(fmt.Sprintf(`[{"Name":"box","Id":%q}]`, live)), nil
	}}, (*exec.Cmd).Run, io.Discard)
	if err = o.create(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	mount := fmt.Sprintf(`[{"Destination":"/run/jailbox-sshd","Type":"bind","Source":%q,"RW":false}]`, s.root()+"/server")
	const env = `["JAILBOX_SSH_PROXY_URL="]`
	for _, tc := range []struct {
		mode                        os.FileMode
		current, saved, mounts, env string
		ok                          bool
	}{
		{0640, id, id, mount, env, true}, {0600, id, id, mount, env, true}, {0664, id, id, mount, env, false},
		{0640, other, id, mount, env, false}, {0640, id, other, mount, env, false}, {0640, id, "", mount, env, false},
		{0640, id, id, "[]", env, false}, {0640, id, id, mount, "null", false}, {0640, id, id, mount, "[]", false},
		{0640, id, id, mount, `["JAILBOX_SSH_PROXY_URL=wrong"]`, false}, {0640, id, id, mount, `["JAILBOX_SSH_PROXY_URL=","JAILBOX_SSH_PROXY_URL="]`, false},
	} {
		live = tc.current
		writeFixture(t, s.root()+"/container-id", id+"\n", tc.mode)
		entry := podman.Observation{Data: []byte(fmt.Sprintf(`{"Id":%q,"Mounts":%s,"Config":{"Env":%s}}`, tc.saved, tc.mounts, tc.env))}
		if tc.saved == "" {
			entry = podman.Observation{Error: "failed inspection"}
		}
		state := compatibility.Snapshot{Containers: map[string]podman.Observation{"box": entry}}
		before := credentialSnapshot(t, s.root())
		err = o.Resume(t.Context(), state, s.dir, s.host, s.port, "")
		if (err == nil) != tc.ok || live != id && !strings.Contains(err.Error(), "belongs to a different container") || !reflect.DeepEqual(before, credentialSnapshot(t, s.root())) {
			t.Fatal(tc, err)
		}
	}
}
