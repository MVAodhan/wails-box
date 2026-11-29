package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// OpenTerminal opens a macOS Terminal window with an SSH session into the
// sandbox's box. The Box API key (the SSH password) is supplied automatically
// through an SSH_ASKPASS helper, so the user never types or sees it; the
// returned command string is only for the UI's toast.
func (s *SandboxService) OpenTerminal(id string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("opening a terminal is only supported on macOS")
	}
	boxID, err := s.lookupBoxID(id)
	if err != nil {
		return "", err
	}
	if boxID == "" {
		return "", errors.New("this sandbox has no cloud box to connect to")
	}
	if err := s.ensureBoxAPIKey(); err != nil {
		return "", err
	}

	if err := s.ensureTerminalHelpers(); err != nil {
		return "", err
	}
	script, err := s.connectScript(boxID)
	if err != nil {
		return "", err
	}

	if err := exec.Command("open", "-a", "Terminal", script).Run(); err != nil {
		return "", fmt.Errorf("open terminal: %w", err)
	}
	return fmt.Sprintf("ssh %s@%s", boxID, strings.TrimPrefix(s.boxClient.BaseURL, "https://")), nil
}

// ensureTerminalHelpers installs (idempotently) what the spawned terminal
// needs: the API key stored 0600 and the askpass helper that prints it. The
// per-box connect script (connectScript) wires the helper into ssh.
func (s *SandboxService) ensureTerminalHelpers() error {
	binDir := filepath.Join(s.dataDir, "bin")
	secretDir := filepath.Join(s.dataDir, "secret")
	sshDir := filepath.Join(s.dataDir, "ssh")
	for _, dir := range []string{binDir, secretDir, sshDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create ssh helper dirs: %w", err)
		}
	}

	// The key is already in plaintext (~/.zshrc or .envrc) on this machine,
	// so a 0600 file keeps the same posture while avoiding the `ps` exposure
	// of feeding it to `security add-generic-password` as an argument.
	secretPath := filepath.Join(secretDir, "api-key")
	if err := os.WriteFile(secretPath, []byte(s.boxClient.APIKey), 0o600); err != nil {
		return fmt.Errorf("store api key for ssh: %w", err)
	}

	askpass := "#!/bin/sh\n" +
		"# Prints the Box API key as the SSH password (installed by box_create).\n" +
		"cat \"" + secretPath + "\" 2>/dev/null\n"
	askpassPath := filepath.Join(binDir, "box-askpass")
	if err := os.WriteFile(askpassPath, []byte(askpass), 0o700); err != nil {
		return fmt.Errorf("install askpass helper: %w", err)
	}
	return nil
}

// unsafeNameChars matches characters that are not filename-safe; box ids
// (e.g. "proud-cheetah-78388") are expected to be alphanumerics and hyphens.
var unsafeNameChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// connectScriptPath returns the path of the per-box .command file Terminal.app
// runs for this box.
func (s *SandboxService) connectScriptPath(boxID string) (string, error) {
	if unsafeNameChars.MatchString(boxID) {
		return "", fmt.Errorf("box id %q contains unexpected characters", boxID)
	}
	return filepath.Join(s.dataDir, "ssh", "connect-"+boxID+".command"), nil
}

// connectScript writes (idempotently) the .command file Terminal.app runs for
// this box and returns its path. The file contains no secrets — only the
// user@host target.
func (s *SandboxService) connectScript(boxID string) (string, error) {
	path, err := s.connectScriptPath(boxID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create ssh dir: %w", err)
	}

	host := strings.TrimPrefix(s.boxClient.BaseURL, "https://")
	askpassPath := filepath.Join(s.dataDir, "bin", "box-askpass")
	// SSH_ASKPASS_REQUIRE=force makes ssh take the password from the askpass
	// helper instead of prompting (OpenSSH >= 8.4, bundled with macOS).
	// StrictHostKeyChecking=accept-new auto-accepts a first-seen host key
	// (trust-on-first-use) — with force, the yes/no prompt would otherwise be
	// answered by the askpass helper and fail. Changed keys are still
	// rejected.
	script := "#!/bin/sh\n" +
		"# Connect to the sandbox " + boxID + " (created by box_create).\n" +
		"export SSH_ASKPASS=\"" + askpassPath + "\"\n" +
		"export SSH_ASKPASS_REQUIRE=force\n" +
		"export DISPLAY=\"${DISPLAY:-:0}\"\n" +
		"/usr/bin/ssh -o StrictHostKeyChecking=accept-new " + boxID + "@" + host + "\n" +
		"echo \"\"\n" +
		"echo \"Disconnected from " + boxID + ".\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return "", fmt.Errorf("write connect script: %w", err)
	}
	return path, nil
}

// removeConnectScript deletes the per-box .command file. A missing file is a
// no-op — the script only exists after a terminal has been opened for the
// box.
func (s *SandboxService) removeConnectScript(boxID string) error {
	path, err := s.connectScriptPath(boxID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove connect script: %w", err)
	}
	return nil
}
