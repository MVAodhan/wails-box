package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Helpers for registering/unregistering created boxes as SSH connections in
// Zed's user settings. The file is JSONC (comments + trailing commas), so
// entries are inserted/removed textually instead of unmarshal/marshal,
// preserving the rest of the file byte-for-byte.

// SSHConnection mirrors one entry of "ssh_connections" in Zed's settings.json.
// Only host + username on first init; Zed fills in the rest when you connect.
type SSHConnection struct {
	Host     string `json:"host"`
	Username string `json:"username"`
}

// matchingBracket returns the index of the ']' matching the '[' at openIdx,
// skipping strings and comments (Zed's settings.json is JSONC).
func matchingBracket(src string, openIdx int) (int, error) {
	depth := 0
	for i := openIdx; i < len(src); i++ {
		switch c := src[i]; {
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return i, nil
			}
		case c == '"':
			i++
			for i < len(src) && src[i] != '"' {
				if src[i] == '\\' {
					i++
				}
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
		}
	}
	return 0, fmt.Errorf("unterminated ssh_connections array")
}

// appendSSHConnection adds an entry to the "ssh_connections" array in Zed's
// settings.json. Safe to call twice for the same box.
func appendSSHConnection(path, host, username string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := string(data)

	keyIdx := strings.Index(src, `"ssh_connections"`)
	if keyIdx == -1 {
		return fmt.Errorf("ssh_connections not found in %s", path)
	}
	openIdx := strings.Index(src[keyIdx:], "[")
	if openIdx == -1 {
		return fmt.Errorf("ssh_connections is not an array")
	}
	openIdx += keyIdx
	closeIdx, err := matchingBracket(src, openIdx)
	if err != nil {
		return err
	}

	// Idempotent: skip if this box is already registered.
	if strings.Contains(src[openIdx:closeIdx+1], `"`+username+`"`) {
		return nil
	}

	conn := SSHConnection{
		Host:     host,
		Username: username,
	}
	entry, err := json.MarshalIndent(conn, "", "  ")
	if err != nil {
		return err
	}
	// Re-indent from 2-space to the file's 4-space array nesting.
	var sb strings.Builder
	for _, line := range strings.Split(string(entry), "\n") {
		sb.WriteString("    ")
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	prefixed := strings.TrimRight(sb.String(), "\n")

	var updated string
	if strings.TrimSpace(src[openIdx+1:closeIdx]) == "" {
		// Empty array: no leading comma.
		updated = src[:openIdx+1] + "\n" + prefixed + "\n  " + src[closeIdx:]
	} else {
		head := strings.TrimRight(src[:closeIdx], " \t\n\r")
		updated = head + ",\n" + prefixed + "\n  " + src[closeIdx:]
	}

	return writeSettings(path, updated)
}

// writeSettings writes the updated settings text back, preserving file permissions.
func writeSettings(path, updated string) error {
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	return os.WriteFile(path, []byte(updated), perm)
}

// entryUsername extracts the "username" value from one ssh_connections entry.
func entryUsername(obj string) string {
	k := strings.Index(obj, `"username"`)
	if k == -1 {
		return ""
	}
	rest := obj[k+len(`"username"`):]
	colon := strings.Index(rest, ":")
	if colon == -1 {
		return ""
	}
	rest = strings.TrimSpace(rest[colon+1:])
	if len(rest) < 2 || rest[0] != '"' {
		return ""
	}
	var sb strings.Builder
	for i := 1; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
			sb.WriteByte(rest[i])
			continue
		}
		if rest[i] == '"' {
			return sb.String()
		}
		sb.WriteByte(rest[i])
	}
	return ""
}

// removeSSHConnection removes the entry with the given username from the
// "ssh_connections" array in Zed's settings.json. Like appendSSHConnection,
// the entry is cut out textually to preserve comments and formatting.
// A missing array or entry is a no-op, so it is safe to call for any box id.
func removeSSHConnection(path, username string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := string(data)

	keyIdx := strings.Index(src, `"ssh_connections"`)
	if keyIdx == -1 {
		return nil
	}
	rel := strings.Index(src[keyIdx:], "[")
	if rel == -1 {
		return nil
	}
	openIdx := keyIdx + rel
	closeIdx, err := matchingBracket(src, openIdx)
	if err != nil {
		return err
	}

	// Walk the array's top-level objects looking for the matching username.
	objStart := -1
	depth := 0
	for i := openIdx + 1; i < closeIdx; i++ {
		switch c := src[i]; {
		case c == '{':
			if depth == 0 {
				objStart = i
			}
			depth++
		case c == '}':
			depth--
			if depth == 0 && objStart >= 0 {
				if entryUsername(src[objStart:i+1]) == username {
					// Cut the entry's whole line out, newline included.
					s := strings.LastIndexByte(src[:objStart], '\n') + 1
					e := closeIdx
					if nl := strings.IndexByte(src[i+1:], '\n'); nl != -1 {
						e = i + 1 + nl + 1 // past the entry line's newline
					}
					if e > closeIdx {
						e = closeIdx
					}
					if strings.TrimSpace(src[i+1:closeIdx]) == "" {
						// Last entry: also drop the comma left dangling before
						// ']' on the previous line, keeping that line's newline.
						b := s
						for b > 0 && (src[b-1] == ' ' || src[b-1] == '\t' || src[b-1] == '\n' || src[b-1] == '\r') {
							b--
						}
						if b > 0 && src[b-1] == ',' {
							return writeSettings(path, src[:b-1]+src[b:s]+src[e:])
						}
					}
					return writeSettings(path, src[:s]+src[e:])
				}
				objStart = -1
			}
		case c == '"':
			i++
			for i < closeIdx && src[i] != '"' {
				if src[i] == '\\' {
					i++
				}
				i++
			}
		case c == '/' && i+1 < closeIdx && src[i+1] == '/':
			for i < closeIdx && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < closeIdx && src[i+1] == '*':
			i += 2
			for i+1 < closeIdx && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
		}
	}
	return nil
}
