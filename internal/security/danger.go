package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// DangerRule defines a configurable dangerous command rule matched against parsed command tokens.
type DangerRule struct {
	Command       string   `json:"command"`
	RequiredFlags []string `json:"required_flags,omitempty"` // any of these flags triggers if present; empty means any invocation triggers
	Subcommand    string   `json:"subcommand,omitempty"`     // e.g. "push" for git
	Reason        string   `json:"reason"`
}

// DangerConfig holds configurable dangerous command rules stored in ~/.devcockpit/danger.json.
type DangerConfig struct {
	Rules []DangerRule `json:"rules"`
}

// DefaultDangerConfig returns the built-in word-based dangerous command rules.
func DefaultDangerConfig() DangerConfig {
	return DangerConfig{
		Rules: []DangerRule{
			{Command: "rm", RequiredFlags: []string{"-r", "-rf", "-fr", "--recursive"}, Reason: "recursive file deletion (rm)"},
			{Command: "sudo", Reason: "elevated privilege command (sudo)"},
			{Command: "mkfs", Reason: "filesystem format (mkfs)"},
			{Command: "dd", Reason: "raw disk/block copy (dd)"},
			{Command: "git", Subcommand: "push", RequiredFlags: []string{"--force", "-f", "--force-with-lease"}, Reason: "forced git push"},
			{Command: "shutdown", Reason: "system shutdown"},
			{Command: "reboot", Reason: "system reboot"},
			{Command: "halt", Reason: "system halt"},
			{Command: "chmod", RequiredFlags: []string{"777"}, Reason: "world-writable permissions (chmod 777)"},
		},
	}
}

// LoadDangerConfig reads ~/.devcockpit/danger.json, falling back to DefaultDangerConfig if absent.
func LoadDangerConfig(path string) (DangerConfig, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DefaultDangerConfig(), nil
		}
		path = filepath.Join(home, ".devcockpit", "danger.json")
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return DefaultDangerConfig(), nil
	}
	if err != nil {
		return DefaultDangerConfig(), err
	}
	var cfg DangerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultDangerConfig(), err
	}
	return cfg, nil
}

// IsDangerousCommand checks cmd against DefaultDangerConfig using parsed command words.
func IsDangerousCommand(cmd string) (bool, string) {
	return DefaultDangerConfig().Check(cmd)
}

// Check parses cmd into shell segments and words, matching only command positions and flags.
func (c DangerConfig) Check(cmd string) (bool, string) {
	segments := splitShellSegments(cmd)
	for _, tokens := range segments {
		if len(tokens) == 0 {
			continue
		}
		// Skip leading VAR=val assignments (e.g. FOO=1 sudo id)
		idx := 0
		for idx < len(tokens) && isEnvAssign(tokens[idx]) {
			idx++
		}
		if idx >= len(tokens) {
			continue
		}

		cmdWord := strings.ToLower(filepath.Base(tokens[idx]))
		args := tokens[idx+1:]

		// Handle mkfs.ext4 / mkfs.xfs variants cleanly as command word
		baseCmd := cmdWord
		if strings.HasPrefix(cmdWord, "mkfs.") {
			baseCmd = "mkfs"
		}

		for _, rule := range c.Rules {
			if strings.ToLower(rule.Command) != baseCmd {
				continue
			}
			if rule.Subcommand != "" {
				if len(args) == 0 || strings.ToLower(args[0]) != strings.ToLower(rule.Subcommand) {
					continue
				}
			}
			if len(rule.RequiredFlags) == 0 {
				return true, rule.Reason
			}
			if hasAnyFlagOrCluster(args, rule.RequiredFlags) {
				return true, rule.Reason
			}
		}

		// Also check parsed SQL destructive verbs only if first word is a SQL statement keyword
		if len(tokens[idx:]) >= 2 {
			w0 := strings.ToUpper(tokens[idx])
			w1 := strings.ToUpper(tokens[idx+1])
			if (w0 == "DROP" && (w1 == "TABLE" || w1 == "DATABASE")) || (w0 == "TRUNCATE" && w1 == "TABLE") {
				return true, "destructive SQL statement"
			}
		}
	}
	return false, ""
}

func hasAnyFlagOrCluster(args []string, flags []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		for _, f := range flags {
			if a == f {
				return true
			}
			// Handle combined short flags like -rf or -fr matching -r
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(f) == 2 && strings.HasPrefix(f, "-") {
				if strings.ContainsRune(a[1:], rune(f[1])) {
					return true
				}
			}
		}
	}
	return false
}

func isEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for _, r := range tok[:eq] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

// splitShellSegments splits a shell line on unquoted ;, &&, ||, |, and newlines into word slices.
func splitShellSegments(s string) [][]string {
	var segments [][]string
	var curTokens []string
	var cur strings.Builder
	inToken := false
	var quote rune

	flushToken := func() {
		if inToken {
			curTokens = append(curTokens, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	flushSeg := func() {
		flushToken()
		if len(curTokens) > 0 {
			segments = append(segments, curTokens)
			curTokens = nil
		}
	}

	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			if r == '\\' && quote == '"' && i+1 < len(runes) {
				i++
				cur.WriteRune(runes[i])
				inToken = true
				continue
			}
			if r == quote {
				quote = 0
				inToken = true
				continue
			}
			cur.WriteRune(r)
			inToken = true
			continue
		}

		switch r {
		case '\'', '"':
			quote = r
			inToken = true
		case '\\':
			if i+1 < len(runes) {
				i++
				cur.WriteRune(runes[i])
				inToken = true
			}
		case ' ', '\t':
			flushToken()
		case ';', '\n':
			flushSeg()
		case '|', '&':
			flushSeg()
			if i+1 < len(runes) && runes[i+1] == r {
				i++
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	flushSeg()
	return segments
}
