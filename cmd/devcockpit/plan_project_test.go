package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInferPlanProject(t *testing.T) {
	t.Run("workspace plan uses workspace basename", func(t *testing.T) {
		proj, src := inferPlanProject(
			"/Users/dev/Desktop/Projects/Live_update/docs/plan.md",
			"# Plan",
			"/Users/dev/Desktop/Projects/Live_update",
		)
		if proj != "Live_update" || src != "workspace" {
			t.Fatalf("got (%q, %q), want (%q, %q)", proj, src, "Live_update", "workspace")
		}
	})

	t.Run("antigravity brain plan infers project from file URI", func(t *testing.T) {
		proj, src := inferPlanProject(
			"/Users/dev/.gemini/antigravity/brain/abc-123/implementation_plan.md",
			"Edited [main.go](file:///Users/dev/Desktop/Projects/MyApp/cmd/main.go)",
			"/Users/dev/Desktop/Projects/Live_update",
		)
		if proj != "MyApp" || src != "antigravity" {
			t.Fatalf("got (%q, %q), want (%q, %q)", proj, src, "MyApp", "antigravity")
		}
	})

	t.Run("antigravity brain plan infers project from transcript.jsonl", func(t *testing.T) {
		tmp := t.TempDir()
		convDir := filepath.Join(tmp, ".gemini", "antigravity", "brain", "conv-1")
		logsDir := filepath.Join(convDir, ".system_generated", "logs")
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		transcript := `{"workspaceUris":["file:///Users/dev/Projects/CoolRepo"]}` + "\n"
		if err := os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(transcript), 0o644); err != nil {
			t.Fatal(err)
		}

		proj, src := inferPlanProject(
			filepath.Join(convDir, "walkthrough.md"),
			"No file links here",
			"",
		)
		if proj != "CoolRepo" || src != "antigravity" {
			t.Fatalf("got (%q, %q), want (%q, %q)", proj, src, "CoolRepo", "antigravity")
		}
	})

	t.Run("antigravity brain plan falls back to Antigravity", func(t *testing.T) {
		proj, src := inferPlanProject(
			"/Users/dev/.gemini/antigravity/brain/xyz-999/implementation_plan.md",
			"General notes without links",
			"/Users/dev/Desktop/Projects/Live_update",
		)
		if proj != "Antigravity" || src != "antigravity" {
			t.Fatalf("got (%q, %q), want (%q, %q)", proj, src, "Antigravity", "antigravity")
		}
	})
}
