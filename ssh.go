package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// copyToClipboard writes text to the macOS clipboard via pbcopy. Secrets
// copied this way never pass through the frontend or the logs.
func copyToClipboard(text string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copy to clipboard: %w", err)
	}
	return nil
}

// CopySSHCommand copies the terminal command for SSH-ing into the sandbox's
// box (`ssh <box-id>@<host>`) and returns it so the UI can show what was
// copied. The username is the Upstash box id — the same identifier the
// Upstash console prints, and the username the Zed SSH connection is
// registered with. The command never contains the password, so it is safe
// to paste into any terminal.
func (s *SandboxService) CopySSHCommand(id string) (string, error) {
	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return "", err
	}
	if boxID == "" {
		return "", errors.New("this sandbox has no cloud box to connect to")
	}

	command := fmt.Sprintf("ssh %s@%s", boxID, strings.TrimPrefix(s.boxClient.BaseURL, "https://"))
	if err := copyToClipboard(command); err != nil {
		return "", err
	}
	return command, nil
}

// CopySSHPassword puts the Box API key on the clipboard so it can be pasted
// as the SSH password (the Upstash console's "# Password is your API key").
// The key stays inside the Go process: pbcopy runs here and only an error is
// returned to the frontend.
func (s *SandboxService) CopySSHPassword() error {
	if err := s.ensureBoxAPIKey(); err != nil {
		return err
	}
	return copyToClipboard(s.boxClient.APIKey)
}
