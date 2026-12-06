package main

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	fileURIRe      = regexp.MustCompile(`file://(/[^\s)#"'\]]+)`)
	workspaceURIRe = regexp.MustCompile(`"workspaceUris"\s*:\s*\[\s*"file://([^"]+)"`)
)

// inferPlanProject determines which project a Markdown plan belongs to and its source ("workspace" or "antigravity").
func inferPlanProject(planPath, content, workspaceDir string) (project string, source string) {
	slashPath := filepath.ToSlash(filepath.Clean(planPath))
	cleanWS := ""
	if workspaceDir != "" {
		cleanWS = filepath.ToSlash(filepath.Clean(workspaceDir))
	}

	const brainMarker = "/.gemini/antigravity/brain/"
	if idx := strings.Index(slashPath, brainMarker); idx >= 0 {
		source = "antigravity"
		// Extract conversation directory: <home>/.gemini/antigravity/brain/<conv-id>
		rest := slashPath[idx+len(brainMarker):]
		if parts := strings.SplitN(rest, "/", 2); len(parts) >= 1 && parts[0] != "" {
			convDir := slashPath[:idx+len(brainMarker)] + parts[0]
			if p := projectFromTranscript(filepath.FromSlash(convDir)); p != "" {
				return p, source
			}
		}
		if p := projectFromContentURIs(content, cleanWS); p != "" {
			return p, source
		}
		return "Antigravity", source
	}

	source = "workspace"
	if cleanWS != "" {
		return filepath.Base(filepath.FromSlash(cleanWS)), source
	}
	dir := filepath.Dir(planPath)
	if dir != "." && dir != "/" {
		return filepath.Base(dir), source
	}
	return "Workspace", source
}

func projectFromTranscript(convDir string) string {
	transcriptPath := filepath.Join(convDir, ".system_generated", "logs", "transcript.jsonl")
	f, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	head := string(buf[:n])
	if m := workspaceURIRe.FindStringSubmatch(head); len(m) >= 2 {
		decoded, err := url.PathUnescape(m[1])
		if err != nil {
			decoded = m[1]
		}
		base := filepath.Base(filepath.Clean(decoded))
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	return ""
}

func projectFromContentURIs(content, cleanWS string) string {
	matches := fileURIRe.FindAllStringSubmatch(content, 20)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		p, err := url.PathUnescape(m[1])
		if err != nil {
			p = m[1]
		}
		p = filepath.ToSlash(filepath.Clean(p))
		if strings.Contains(p, "/.gemini/antigravity/") {
			continue
		}
		if cleanWS != "" && (p == cleanWS || strings.HasPrefix(p, cleanWS+"/")) {
			return filepath.Base(filepath.FromSlash(cleanWS))
		}
		if proj := extractProjectSegment(p); proj != "" {
			return proj
		}
	}
	return ""
}

func extractProjectSegment(slashPath string) string {
	anchors := []string{"/Projects/", "/projects/", "/repos/", "/work/", "/workspace/", "/src/", "/Desktop/"}
	for _, anchor := range anchors {
		if idx := strings.Index(slashPath, anchor); idx >= 0 {
			rest := slashPath[idx+len(anchor):]
			if seg, _, _ := strings.Cut(rest, "/"); seg != "" {
				return seg
			}
		}
	}
	return ""
}
