package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellHookInstallAndUninstall(t *testing.T) {
	dir := t.TempDir()
	zshrc := filepath.Join(dir, ".zshrc")
	if err := os.WriteFile(zshrc, []byte("export PATH=$HOME/bin:$PATH\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Idempotent double install
	if err := InstallHook(zshrc, ZshHook()); err != nil {
		t.Fatal(err)
	}
	if err := InstallHook(zshrc, ZshHook()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(zshrc)
	if strings.Count(string(data), hookStartMarker) != 1 {
		t.Fatalf("expected exactly 1 hook block, got:\n%s", string(data))
	}
	if !strings.Contains(string(data), "DEVCOCKPIT_IDE_HOOK") {
		t.Fatal("missing DEVCOCKPIT_IDE_HOOK guard")
	}

	removed, err := RemoveHook(zshrc)
	if err != nil || !removed {
		t.Fatalf("expected removal=true, err=%v", err)
	}
	after, _ := os.ReadFile(zshrc)
	if strings.Contains(string(after), "devcockpit") {
		t.Fatalf("hook should be completely removed, got:\n%s", string(after))
	}
	if !strings.Contains(string(after), "export PATH=$HOME/bin:$PATH") {
		t.Fatalf("existing profile lines damaged:\n%s", string(after))
	}
}
