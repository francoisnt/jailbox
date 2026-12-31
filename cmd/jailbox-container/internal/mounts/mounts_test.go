package mounts

import (
	"strings"
	"testing"
)

func TestMountFlags(t *testing.T) {
	data := `10 1 0:1 / /project ro - ext4 /dev/root rw
11 10 0:1 /a /project/a ro - ext4 /dev/root rw
12 11 0:1 /a/b /project/a/b rw - ext4 /dev/root rw
13 12 0:1 /a/b/c /project/a/b/c ro - ext4 /dev/root rw
14 13 0:1 /a/b/c/d /project/a/b/c/d rw - ext4 /dev/root rw
16 10 0:1 / /name\040with\011space\012\134134 ro,nosuid - tmpfs tmpfs rw
`
	table, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]string{"/project": "ro", "/project/a": "ro", "/project/a/b": "rw", "/project/a/b/c": "ro", "/project/a/b/c/d": "rw", "/name with\tspace\n\\134": "ro"} {
		if !table.Mode(path, mode) || table.Mode(path, "ro") == table.Mode(path, "rw") {
			t.Fatal(path)
		}
	}
	if _, err := Parse(data + "bad"); err == nil {
		t.Fatal("partial mount table accepted")
	}
}

func TestAuthentication(t *testing.T) {
	const row = "1 2 0:3 / /auth ro - tmpfs tmpfs rw\n"
	for data, want := range map[string]string{row: "", row + row: "cannot determine", strings.Replace(row, " ro ", " rw ", 1): "writable (rw)", strings.Replace(row, "/auth", "/other", 1): "not a mount point", row + "4 1 0:5 / /auth/key rw - tmpfs tmpfs rw\n": "inside authentication material: /auth/key"} {
		table, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		err = table.Immutable("/auth")
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Fatal(data, err)
		}
	}
}
