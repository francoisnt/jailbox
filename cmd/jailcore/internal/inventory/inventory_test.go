package inventory

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podmantest"
)

func fixture(t *testing.T, run func(...string) ([]byte, error)) Inventory {
	return Inventory{t.Context(), podmantest.Engine{Run: run}, io.Discard}
}

func TestStatus(t *testing.T) {
	absent := exec.Command("false").Run()
	resources := []Target{Container("dev"), Container("proxy"), Network("net"), Network("internal"), Network("external"), Volume("home")}
	for mask := range 1 << len(resources) {
		for _, running := range []bool{false, true} {
			calls := 0
			i := fixture(t, func(args ...string) ([]byte, error) {
				calls++
				if strings.Join(args, " ") == "network ls --format json" {
					var rows []string
					for j, r := range resources {
						if r.Kind == "network" && mask&(1<<j) != 0 {
							rows = append(rows, fmt.Sprintf(`{"name":%q}`, r.Name))
						}
					}
					return []byte("[" + strings.Join(rows, ",") + "]"), nil
				}
				if args[1] == "inspect" && args[2] == "dev" {
					return fmt.Appendf(nil, `[{"Name":"dev","State":{"Running":%t}}]`, running), nil
				}
				for j, r := range resources {
					if args[1] == "exists" && args[0]+":"+args[2] == r.String() {
						if mask&(1<<j) != 0 {
							return nil, nil
						}
						return nil, absent
					}
				}
				t.Fatalf("unexpected %q", args)
				return nil, nil
			})
			want := "stopped"
			if mask == 0 {
				want = "absent"
			} else if mask&1 != 0 && running {
				want = "running"
			}
			if got, err := i.Status("dev", resources); err != nil || got != want || calls != 4+mask&1 {
				t.Fatalf("%d %t got %q %v in %d calls", mask, running, got, err, calls)
			}
		}
	}
}

func TestIncompleteInspection(t *testing.T) {
	for _, row := range []string{"", "[]", "null", "[{}]", `[{"Name":"dev","State":{}}]`, `[{"Name":"other","State":{"Running":true}}]`, `[{"Name":"dev","State":{"Running":true}}]`} {
		i := fixture(t, func(a ...string) ([]byte, error) {
			if a[1] == "ls" {
				return []byte("[]"), nil
			}
			if a[1] == "exists" {
				return nil, nil
			}
			if strings.Contains(row, "true") {
				return []byte(row), errors.New("inspection failed")
			}
			return []byte(row), nil
		})
		if got, err := i.Status("dev", []Target{Container("dev")}); err == nil || got != "" {
			t.Fatalf("accepted %q", row)
		}
	}
}

func TestCleanupInventory(t *testing.T) {
	var listing string
	var failure error
	calls := 0
	i := fixture(t, func(a ...string) ([]byte, error) {
		calls++
		switch strings.Join(a, " ") {
		case "network ls --format json":
			return []byte(listing), failure
		case "volume exists home", "container exists dev":
			return nil, nil
		default:
			t.Fatalf("unexpected %q", a)
			return nil, nil
		}
	})
	args := []Target{Container("dev"), Network("a"), Network("b"), Volume("home")}
	for _, listing = range []string{"", "null", "{}", "[{}]", `[{"Name":"a"},{"Name":"a"}]`} {
		if got, err := i.Status("dev", args); err == nil || got != "" {
			t.Fatal("status accepted", listing)
		}
		if got, err := i.Present(args); err == nil || got != nil {
			t.Fatal("accepted", listing)
		}
	}
	for _, listing = range []string{"[]", `[{"Name":"ab"},{"Name":"b"}]`} {
		want := []Target{Container("dev"), Volume("home")}
		if listing != "[]" {
			want = []Target{Container("dev"), Network("b"), Volume("home")}
		}
		calls = 0
		if got, err := i.Present(args); err != nil || !slices.Equal(got, want) || calls != 3 {
			t.Fatal(got, err, calls)
		}
		failure = errors.New("partial")
		if got, err := i.Status("dev", args); err == nil || got != "" {
			t.Fatal("status accepted", listing)
		}
		if got, err := i.Present(args); err == nil || got != nil {
			t.Fatal("accepted", listing)
		}
		failure = nil
	}
}

func TestFailedStopStillTriesPlainRemoval(t *testing.T) {
	var calls []string
	i := fixture(t, func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "stop" {
			return nil, errors.New("already stopped")
		}
		return nil, nil
	})
	if err := i.remove(Container("dev")); err != nil || strings.Join(calls, ",") != "stop dev,rm dev" {
		t.Fatal(calls, err)
	}
}

func TestFailedRemovalBlocksDependencies(t *testing.T) {
	for _, failed := range []string{"rm dev", "network rm net"} {
		var calls []string
		i := fixture(t, func(a ...string) ([]byte, error) {
			cmd := strings.Join(a, " ")
			calls = append(calls, cmd)
			if cmd == failed || a[1] == "exists" {
				return nil, errors.New("failure")
			}
			return nil, nil
		})
		if err := i.Remove([]Target{Container("dev"), Network("net"), Volume("home")}); err == nil || calls[len(calls)-2] != failed || !strings.Contains(calls[len(calls)-1], " exists ") {
			t.Fatal(calls, err)
		}
	}
}

func TestHome(t *testing.T) {
	for value, want := range map[string]string{`{}`: "false", `null`: "false", `{"jailbox.ephemeral-home":"true"}`: "true", `{"jailbox.ephemeral-home":"false"}`: "false", `{"jailbox.ephemeral-home":"true\n"}`: "corrupt", `{"jailbox.ephemeral-home":""}`: "corrupt"} {
		i := fixture(t, func(a ...string) ([]byte, error) {
			if strings.Join(a, " ") != "volume inspect home" {
				t.Fatal(a)
			}
			return []byte(`[{"Name":"home","Labels":` + value + `}]`), nil
		})
		if got, err := i.Retention("home"); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	i := fixture(t, func(a ...string) ([]byte, error) {
		switch strings.Join(a, " ") {
		case "volume create --label jailbox.ephemeral-home=false --label jailbox.home-generation=plain --opt o=uid=0,gid=0 home":
			return nil, errors.New("creation failed")
		case "volume inspect home":
			return []byte(`[{"Name":"home"}]`), nil
		default:
			t.Fatal(a)
			return nil, nil
		}
	})
	if err := i.CreateHome(Home{"home", "false", "plain"}); err == nil {
		t.Fatal("ignored creation failure")
	}
	if _, err := i.Retention("home"); err == nil {
		t.Fatal("accepted missing metadata")
	}
}
