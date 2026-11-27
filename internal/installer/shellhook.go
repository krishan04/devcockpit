package installer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	hookStartMarker = "# >>> devcockpit >>>"
	hookEndMarker   = "# <<< devcockpit <<<"
)

// ZshHook returns the guarded POSIX shell hook snippet.
// It is a complete no-op unless DEVCOCKPIT_IDE_HOOK=1 is set by the IDE companion extension.
func ZshHook() string {
	return strings.Join([]string{
		hookStartMarker,
		`if [ -n "$DEVCOCKPIT_IDE_HOOK" ] && [ -z "$DEVCOCKPIT_WRAPPED" ] && command -v devcockpit >/dev/null 2>&1; then`,
		`  export DEVCOCKPIT_WRAPPED=1`,
		`  exec devcockpit wrap-shell`,
		`fi`,
		hookEndMarker,
	}, "\n")
}

// PowerShellHook returns the guarded PowerShell $PROFILE hook snippet.
func PowerShellHook() string {
	return strings.Join([]string{
		hookStartMarker,
		`if ($env:DEVCOCKPIT_IDE_HOOK -and -not $env:DEVCOCKPIT_WRAPPED -and (Get-Command devcockpit -ErrorAction SilentlyContinue)) {`,
		`  $env:DEVCOCKPIT_WRAPPED = "1"`,
		`  & devcockpit wrap-shell`,
		`  exit $LASTEXITCODE`,
		`}`,
		hookEndMarker,
	}, "\n")
}

// InstallHook idempotently appends the guarded hook block to profilePath.
func InstallHook(profilePath string, snippet string) error {
	if err := os.MkdirAll(filepath.Dir(profilePath), 0o755); err != nil {
		return err
	}
	existing, err := os.ReadFile(profilePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := string(existing)
	cleaned := stripHookBlock(content)
	if cleaned != "" && !strings.HasSuffix(cleaned, "\n") {
		cleaned += "\n"
	}
	if cleaned != "" {
		cleaned += "\n"
	}
	updated := cleaned + snippet + "\n"
	return os.WriteFile(profilePath, []byte(updated), 0o644)
}

// RemoveHook completely removes the devcockpit hook block from profilePath.
func RemoveHook(profilePath string) (bool, error) {
	existing, err := os.ReadFile(profilePath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	content := string(existing)
	if !strings.Contains(content, hookStartMarker) {
		return false, nil
	}
	cleaned := stripHookBlock(content)
	if err := os.WriteFile(profilePath, []byte(cleaned), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

func stripHookBlock(content string) string {
	start := strings.Index(content, hookStartMarker)
	if start == -1 {
		return content
	}
	end := strings.Index(content[start:], hookEndMarker)
	if end == -1 {
		return content
	}
	endAbs := start + end + len(hookEndMarker)
	for endAbs < len(content) && (content[endAbs] == '\r' || content[endAbs] == '\n') {
		endAbs++
	}
	before := strings.TrimRight(content[:start], "\r\n")
	after := strings.TrimLeft(content[endAbs:], "\r\n")
	if before == "" {
		return after
	}
	if after == "" {
		return before + "\n"
	}
	return fmt.Sprintf("%s\n\n%s", before, after)
}
