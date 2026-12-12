// jailbox-review is the terminal frontend for host review.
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
	if len(os.Args) < 2 || len(os.Args) > 3 {
		os.Exit(2)
	}
	cli := os.Args[1]
	var branch string
	if len(os.Args) == 3 {
		branch = os.Args[2]
		if branch == "" {
			fmt.Fprintln(os.Stderr, "The sandbox branch name is empty.")
			os.Exit(2)
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if err := checkVersion(cli); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if err := run(ctx, cli, branch, os.Stdin, os.Stdout, os.Stderr); err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "Review interrupted.")
		} else {
			fmt.Fprintln(os.Stderr, "Error:", err)
		}
		os.Exit(1)
	}
}

func checkVersion(cli string) error {
	path := filepath.Join(filepath.Dir(cli), "VERSION")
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
	fmt.Fprintln(output, "\nCommits for review")
	if len(p.Commits) == 0 {
		fmt.Fprintln(output, "  None. The candidate's history is already trusted or approved.")
	}
	for _, commit := range p.Commits {
		fmt.Fprintln(output, " ", commit.ID)
	}

	display, err := newReviewDisplay(ctx, project, p, output, stdout, diagnostics)
	if err != nil {
		return err
	}
	defer os.RemoveAll(display.directory)
	fmt.Fprintln(output, "\nChanges that require review")
	if err := display.show(ctx, p.Commits, true, false, nil); err != nil {
		return err
	}
	fmt.Fprintln(output, "\nFiles touched by the shown commits")
	if len(p.Files) == 0 {
		fmt.Fprintln(output, "  None.")
	}
	for _, file := range p.Files {
		fmt.Fprintf(output, "  %s %s\n", file.Status, strconv.Quote(string(file.Path)))
	}

	reader := bufio.NewReader(input)
	for {
		display.listOmissions(p.Commits)
		if p.LaunchInputs {
			fmt.Fprintln(output, "Changes to launch inputs take effect after you merge them into the host checkout and relaunch the sandbox.")
		}
		fmt.Fprintln(output, "Approval lets the shown review-required changes through git fetch jailbox, jailbox-check and direct pushes.")
		if len(p.Remote) == 0 {
			fmt.Fprintln(output, "You can still record approval. Git fetch needs a usable review remote to deliver this branch.")
		} else if string(p.Remote) != "jailbox" {
			fmt.Fprintf(output, "Use the review remote %s for this worktree.\n", strconv.Quote(string(p.Remote)))
		}
		fmt.Fprint(output, "Type approve, view-review, view-all, or reject [reject] ")
		if err := output.Flush(); err != nil {
			return err
		}
		answer, err := readAnswer(ctx, reader)
		if err != nil {
			return err
		}
		switch answer {
		case "approve":
			if err := apply(ctx, cli, project, p, output, diagnostics); err != nil {
				return err
			}
			if err := output.Flush(); err != nil {
				return err
			}
			return offerIntegration(ctx, project, p, reader, stdout, diagnostics)
		case "view-review", "view-all":
			if err := display.show(ctx, p.Commits, answer == "view-review", true, input); err != nil {
				fmt.Fprintln(diagnostics, "Viewer:", err)
			}
		default:
			fmt.Fprintln(output, "Review rejected.")
			return nil
		}
	}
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
