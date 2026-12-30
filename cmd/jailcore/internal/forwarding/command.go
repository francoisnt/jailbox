package forwarding

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Run dispatches forwarding operations in their own process.
func Run(operation string, args []string) error {
	counts := map[string]int{
		"describe": 3, "publish": 3, "storage": 1, "retire": 1, "check": 2,
		"wait-forwarding": 4, "start": 4, "serve": 3, "request": 1, "recovery-plan": 3,
	}
	if count, ok := counts[operation]; !ok || len(args) != count {
		return errors.New("invalid host forwarding operation or arguments")
	}
	unix.Umask(0077)
	switch operation {
	case "describe":
		timer := time.AfterFunc(3*time.Second, func() {
			fmt.Fprintln(os.Stderr, "Error: Git relay transport preparation timed out")
			os.Exit(1)
		})
		defer timer.Stop()
		prepared, err := prepare(args[0], args[1], args[2])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(prepared)
	case "publish":
		prepared, err := readInputLimit(os.Stdin, 1<<20)
		if err != nil {
			return err
		}
		return publish(args[0], args[1], args[2], prepared)
	case "storage":
		var saved manifest
		if err := json.NewDecoder(os.Stdin).Decode(&saved); err != nil {
			return err
		}
		return saved.checkStorage(args[0])
	case "retire":
		return retire(args[0])
	case "recovery-plan":
		return recoveryPlan(args[0], args[1], args[2])
	case "check":
		response, err := check(args[0], args[1])
		return printResult(response, err)
	case "wait-forwarding", "start":
		target := forwardingTarget{state: args[0], generation: args[1], config: args[2], host: args[3]}
		if operation == "wait-forwarding" {
			return target.waitForwarding()
		}
		mounts, err := readInputLimit(os.Stdin, 1<<20)
		if err != nil {
			return err
		}
		return target.start(mounts)
	case "serve":
		return serve(args[0], args[1], args[2])
	case "request":
		return request(args[0])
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
