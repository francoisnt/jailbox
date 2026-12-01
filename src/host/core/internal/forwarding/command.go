package forwarding

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Run dispatches private resource operations from the Bash core.
func Run(operation string, args []string) error {
	minimum := map[string]int{
		"capture": 2, "hash": 0, "describe": 4, "publish": 4, "republish": 4,
		"storage": 1, "names": 1, "retire": 1, "check": 2,
		"start": 4, "serve": 3, "request": 1,
		"recovery-plan": 5, "drain": 2,
	}
	count, ok := minimum[operation]
	if !ok || len(args) < count || (operation != "publish" && operation != "republish" && len(args) != count) {
		return errors.New("invalid host forwarding operation or arguments")
	}
	umask := unix.Umask(0077)
	switch operation {
	case "capture":
		contents, err := capture(args[0], args[1])
		return printResult(base64.StdEncoding.EncodeToString(contents), err)
	case "hash", "describe":
		input, err := readInputLimit(os.Stdin, 45000)
		if err != nil {
			return err
		}
		contents, err := decodePolicy(string(input))
		if err != nil {
			return err
		}
		if operation == "hash" {
			return printResult(hash(contents), nil)
		}
		timer := time.AfterFunc(3*time.Second, func() {
			fmt.Fprintln(os.Stderr, "Error: host command forwarding: policy preparation timed out")
			os.Exit(1)
		})
		defer timer.Stop()
		prepared, err := prepare(args[0], args[1], contents, umask)
		if err != nil {
			return err
		}
		if args[3] != "true" && args[3] != "false" {
			return errors.New("invalid host command policy activation")
		}
		if args[2] != "" {
			if !filepath.IsAbs(args[2]) {
				return errors.New("invalid host Git executable")
			}
			prepared.RelayGit = []byte(args[2])
			prepared.RuntimePaths = append(prepared.RuntimePaths, prepared.RelayGit)
		}
		prepared.ActiveRequests, err = activeRequestTypes(args[3] == "true", args[2] != "")
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(prepared)
	case "publish", "republish":
		input := bufio.NewReader(os.Stdin)
		frame, err := input.ReadString('\n')
		if err != nil {
			return err
		}
		contents, err := decodePolicy(frame)
		if err != nil {
			return err
		}
		prepared, err := readInputLimit(input, 1<<20)
		if err != nil {
			return err
		}
		return publish(args[0], args[1], args[2], args[3], args[4:], contents, prepared, operation == "republish")
	case "storage":
		var saved manifest
		if err := json.NewDecoder(os.Stdin).Decode(&saved); err != nil {
			return err
		}
		return saved.checkStorage(args[0])
	case "names":
		if err := inspectState(args[0]); err != nil {
			return err
		}
		names, err := names()
		return printResult(names, err)
	case "retire":
		return retire(args[0])
	case "recovery-plan":
		if args[1] != "true" && args[1] != "false" {
			return errors.New("invalid host command policy activation")
		}
		plan, err := recoveryPlan(args[0], args[1] == "true", args[2], args[3], args[4])
		return printResult(plan, err)
	case "drain":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer cancel()
		return drainRequest(ctx, args[0], args[1], os.Stderr)
	case "check":
		response, err := check(args[0], args[1])
		return printResult(response, err)
	case "start":
		mounts, err := readInputLimit(os.Stdin, 1<<20)
		if err != nil {
			return err
		}
		return start(args[0], args[1], args[2], args[3], mounts)
	case "serve":
		return serve(args[0], args[1], args[2])
	case "request":
		return request(args[0], time.Second)
	}
	return errors.New("unknown host forwarding operation")
}

func printResult(value string, err error) error {
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, value)
	return err
}

func readInputLimit(input io.Reader, limit int64) ([]byte, error) {
	contents, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err == nil && int64(len(contents)) > limit {
		err = errors.New("host forwarding input exceeds its limit")
	}
	return contents, err
}
