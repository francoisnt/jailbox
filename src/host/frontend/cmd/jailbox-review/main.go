// jailbox-review is the terminal frontend for host review and launch permissions.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("expected review or permissions subcommand")
	}
	if err := checkVersion(); err != nil {
		return err
	}
	switch args[0] {
	case "permissions":
		return permissions(ctx, args[1:])
	case "review":
		if len(args) != 2 && len(args) != 3 || args[1] == "" {
			return errors.New("usage: jailbox-review review CLI [BRANCH]")
		}
		var branch string
		if len(args) == 3 {
			branch = args[2]
			if branch == "" {
				return errors.New("the sandbox branch name is empty")
			}
		}
		err := run(ctx, args[1], branch, os.Stdin, os.Stdout, os.Stderr)
		if err != nil && ctx.Err() != nil {
			return errors.New("Review interrupted.")
		}
		return err
	default:
		return errors.New("expected review or permissions subcommand")
	}
}

func checkVersion() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(executable), "..", "VERSION")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return buildversion.Check("dev")
	}
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("could not read the jailbox version")
	}
	stamp, err := os.ReadFile(path)
	if err != nil || string(stamp) != buildversion.Version+"\n" {
		return errors.New("jailbox review helper version mismatch; rebuild the checkout or reinstall jailbox")
	}
	return nil
}

func run(ctx context.Context, cli, branch string, input io.Reader, stdout, diagnostics io.Writer) error {
	output := bufio.NewWriter(stdout)
	defer output.Flush()
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return err
	}
	args := []string{"review-prepare"}
	if branch != "" {
		args = append(args, branch)
	}
	cmd := reviewCommand(ctx, cli, project, args...)
	cmd.Stderr = diagnostics
	data, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("could not prepare the review: %w", err)
	}
	var p reviewprotocol.Prepared
	if err := json.Unmarshal(data, &p); err != nil || len(p.Branch) == 0 || (branch != "" && string(p.Branch) != branch) || p.Token == "" || p.Candidate == "" {
		return errors.New("invalid prepared review response")
	}
	fmt.Fprintf(output, "Sandbox branch %s at %s\n", strconv.Quote(string(p.Branch)), p.Candidate)
	required, total := 0, 0
	for _, commit := range p.Commits {
		for _, change := range commit.Changes {
			total++
			if change.Review {
				required++
			}
		}
	}
	fmt.Fprintf(output, "%d changes across %d files, %d requiring approval.\n", total, len(p.Files), required)

	display, err := newReviewDisplay(ctx, project, p, output, stdout, diagnostics)
	if err != nil {
		return err
	}
	defer os.RemoveAll(display.directory)
	fmt.Fprintln(output, "\nChanges that require review")
	if err := display.show(ctx, p.Commits, true, false, nil); err != nil {
		return err
	}
	reader := bufio.NewReader(input)
	choose := func(prompt string) (string, error) {
		for {
			display.listOmissions(p.Commits)
			if p.LaunchInputs {
				fmt.Fprintln(output, "Changes to launch inputs take effect after you merge them into the host checkout and relaunch the sandbox.")
			}
			fmt.Fprintln(output, "(d) diff all in terminal, (v) view-review or (w) view-all in external viewer")
			fmt.Fprint(output, prompt)
			if err := output.Flush(); err != nil {
				return "", err
			}
			answer, err := readAnswer(ctx, reader)
			if err != nil {
				return "", err
			}
			switch answer {
			case "d", "diff":
				if err := display.show(ctx, p.Commits, false, false, nil); err != nil {
					return "", err
				}
			case "v", "w", "view-review", "view-all":
				if err := display.show(ctx, p.Commits, answer == "v" || answer == "view-review", true, input); err != nil {
					fmt.Fprintln(diagnostics, "Viewer:", err)
				}
			default:
				return answer, nil
			}
		}
	}
	if required > 0 {
		fmt.Fprintln(output, "Approval lets the shown review-required changes through git fetch jailbox, jailbox-check and direct pushes.")
		if len(p.Remote) == 0 {
			fmt.Fprintln(output, "Git fetch needs a usable review remote to deliver this branch.")
		}
		answer, err := choose("(a) approve or (r) reject [reject] ")
		if err != nil {
			return err
		}
		if answer != "approve" && answer != "a" {
			fmt.Fprintln(output, "Review rejected.")
			return nil
		}
		if err := apply(ctx, cli, project, p, output, diagnostics); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(output, "No approval needed.")
	}
	if err := output.Flush(); err != nil {
		return err
	}
	return offerIntegration(ctx, project, p, choose, stdout, diagnostics)
}

func readAnswer(ctx context.Context, reader *bufio.Reader) (string, error) {
	answer := make(chan string, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if err != nil {
			line = ""
		}
		answer <- strings.TrimSpace(line)
	}()
	select {
	case line := <-answer:
		return line, ctx.Err()
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func apply(ctx context.Context, cli, project string, p reviewprotocol.Prepared, output, diagnostics io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := reviewCommand(ctx, cli, project, "review-apply", string(p.Branch), p.Candidate, p.Token)
	cmd.Stderr = diagnostics
	data, err := cmd.Output()
	var result reviewprotocol.Result
	if json.Unmarshal(data, &result) == nil {
		switch result.Result {
		case reviewprotocol.Applied:
			if err == nil {
				fmt.Fprintf(output, "Recorded approval for %s on sandbox branch %s.\n", p.Candidate, strconv.Quote(string(p.Branch)))
				return nil
			}
		case reviewprotocol.ReviewAgain:
			return fmt.Errorf("review again: %s", result.Message)

		}
	}
	return errors.New("the review did not confirm that approval was recorded")
}

func reviewCommand(ctx context.Context, cli, project string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.Dir = project
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	return cmd
}
