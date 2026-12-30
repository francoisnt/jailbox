package gitrelay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
)

const reviewReceiptFile = "review-registration"

// ReviewReceipt identifies the host repository and the registration it owns.
// Path and ref names are stored as bytes so JSON does not change non-UTF-8
// filesystem names. Only the synthetic jailbox address is stored, never an
// upstream URL or credential.
type ReviewReceipt struct {
	Project []byte `json:"project"`
	Name    []byte `json:"name"`
	Address string `json:"address"`
}

func (receipt ReviewReceipt) Remote() ReviewRemote {
	return ReviewRemote{Name: string(receipt.Name), Address: receipt.Address}
}

func (receipt ReviewReceipt) valid() bool {
	id, ok := strings.CutPrefix(receipt.Address, "jailbox::")
	name := string(receipt.Name)
	return filepath.IsAbs(string(receipt.Project)) && !bytes.Contains(receipt.Project, []byte{0}) &&
		!bytes.Contains(receipt.Name, []byte{0}) && !strings.Contains(name, "/") &&
		(name == "jailbox" || strings.HasPrefix(name, "jailbox-")) && ok && projectIDPattern.MatchString(id)
}

// ReadReviewReceipt distinguishes an unregistered project from an unsafe or
// unreadable receipt. Cleanup must not mistake an observation error for absence.
func (state StateLayout) ReadReviewReceipt() (*ReviewReceipt, error) {
	if state.root == "" {
		return nil, errors.New("Git relay state is not initialized")
	}
	data, err := privatefile.Read(filepath.Join(state.root, reviewReceiptFile), 64*1024)
	if err != nil {
		return nil, errors.New("could not read Git review registration receipt")
	}
	if data == nil {
		return nil, nil
	}
	var receipt ReviewReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || !receipt.valid() {
		return nil, errors.New("invalid Git review registration receipt")
	}
	return &receipt, nil
}

// RecordReviewRegistration publishes a receipt only for a verified owned
// registration. It does not replace a different existing receipt: the prior
// registration must be accounted for by the caller before changing ownership.
// The caller serializes registration and state updates with lifecycle work.
func (state StateLayout) RecordReviewRegistration(project string, registration Registration) (err error) {
	if !registration.Available {
		return errors.New("cannot record unavailable Git review registration")
	}
	return state.recordReviewReceipt(project, registration.Remote)
}

// Record the intended registration before creating a remote. Cleanup still
// verifies the actual definition, so an intent alone never authorizes removal
// of an unrelated remote.
func (state StateLayout) recordReviewReceipt(project string, remote ReviewRemote) error {
	receipt := ReviewReceipt{Project: []byte(project), Name: []byte(remote.Name), Address: remote.Address}
	if !receipt.valid() {
		return errors.New("invalid Git review registration receipt")
	}
	previous, err := state.ReadReviewReceipt()
	if err != nil {
		return err
	}
	if previous != nil {
		if bytes.Equal(previous.Project, receipt.Project) && bytes.Equal(previous.Name, receipt.Name) && previous.Address == receipt.Address {
			return nil
		}
		return errors.New("a different Git review registration is already recorded")
	}

	return state.writeReceipt(receipt)
}

func (state StateLayout) writeReceipt(receipt ReviewReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return privatefile.Write(state.root, reviewReceiptFile, data, 0600)
}

// forgetReviewRegistration removes the receipt after its remote was removed
// or found to no longer belong to jailbox.
func (state StateLayout) forgetReviewRegistration() error {
	err := os.Remove(filepath.Join(state.root, reviewReceiptFile))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove Git review registration receipt: %w", err)
	}
	return nil
}
