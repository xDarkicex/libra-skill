package agentdocs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncWritesTheBlockIntoTheHostFiles(t *testing.T) {
	dir := t.TempDir()
	results, err := Sync(dir, nil)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %v, want both hosts", results)
	}
	for _, result := range results {
		if result.Action != ActionCreated {
			t.Fatalf("action = %q, want %q", result.Action, ActionCreated)
		}
		content, err := os.ReadFile(result.Path)
		if err != nil {
			t.Fatalf("read %s: %v", result.Path, err)
		}
		if !strings.Contains(string(content), BeginMarker) {
			t.Fatalf("%s does not hold the block", result.Path)
		}
		if !strings.Contains(string(content), EndMarker) {
			t.Fatalf("%s does not close the block", result.Path)
		}
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	if _, err := Sync(dir, []string{TargetClaude}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	path := filepath.Join(dir, ClaudeFile)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	results, err := Sync(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if results[0].Action != ActionUnchanged {
		t.Fatalf("action = %q, want %q", results[0].Action, ActionUnchanged)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("a second sync changed the file")
	}
}

func TestSyncReplacesAnOutdatedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	outdated := BeginMarker + "\nold text\n" + EndMarker + "\n"
	if err := os.WriteFile(path, []byte(outdated), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	results, err := Sync(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if results[0].Action != ActionUpdated {
		t.Fatalf("action = %q, want %q", results[0].Action, ActionUpdated)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.Contains(string(content), "old text") {
		t.Fatal("the outdated block is still there")
	}
	if !strings.Contains(string(content), "libra-skill") {
		t.Fatal("the current block was not written")
	}
}

func TestSyncKeepsTheTextAroundTheBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	original := "# My project\n\nRules of my own.\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Sync(dir, []string{TargetClaude}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(content), "Rules of my own.") {
		t.Fatal("the text around the block was dropped")
	}
	if !strings.HasPrefix(string(content), original) {
		t.Fatal("the block was not appended after the text")
	}
}

func TestStatusReportsAMissingFile(t *testing.T) {
	dir := t.TempDir()
	states, err := Status(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if states[0].Exists || states[0].Present {
		t.Fatalf("state = %+v, want a missing file", states[0])
	}
}

func TestStatusReportsACurrentBlock(t *testing.T) {
	dir := t.TempDir()
	if _, err := Sync(dir, []string{TargetClaude}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	states, err := Status(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !states[0].Exists || !states[0].Present || !states[0].Current {
		t.Fatalf("state = %+v, want a current block", states[0])
	}
}

func TestStatusReportsAnOutdatedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	outdated := BeginMarker + "\nold text\n" + EndMarker + "\n"
	if err := os.WriteFile(path, []byte(outdated), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	states, err := Status(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !states[0].Present || states[0].Current {
		t.Fatalf("state = %+v, want an outdated block", states[0])
	}
}

func TestTargetsRejectAnUnknownHost(t *testing.T) {
	if _, err := Targets([]string{"nope"}); err == nil {
		t.Fatal("an unknown host was accepted")
	}
}

func TestFileNamesTheHostFile(t *testing.T) {
	name, err := File(TargetClaude)
	if err != nil {
		t.Fatalf("file: %v", err)
	}
	if name != ClaudeFile {
		t.Fatalf("name = %q, want %q", name, ClaudeFile)
	}
	name, err = File(TargetCodex)
	if err != nil {
		t.Fatalf("file: %v", err)
	}
	if name != CodexFile {
		t.Fatalf("name = %q, want %q", name, CodexFile)
	}
}

func TestSyncRefusesAMalformedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	original := "# My project\n\n" + BeginMarker + "\nhost text that is not a block\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := Sync(dir, []string{TargetClaude}); err == nil {
		t.Fatal("a file with unmatched fences was accepted")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(content) != original {
		t.Fatalf("content = %q, want the file left alone", content)
	}
}

func TestSyncDoesNotPairFencesAcrossHostText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	// A begin marker, the host's text, and a complete block: the fences do
	// not pair, and the host's text must survive.
	original := BeginMarker + "\nhost text\n" + BeginMarker + "\nblock\n" + EndMarker + "\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := Sync(dir, []string{TargetClaude}); err == nil {
		t.Fatal("a file with unmatched fences was accepted")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(content), "host text") {
		t.Fatalf("content = %q, want the host's text left alone", content)
	}
}

func TestStatusReportsAMalformedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ClaudeFile)
	if err := os.WriteFile(path, []byte(BeginMarker+"\nhost text\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	states, err := Status(dir, []string{TargetClaude})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !states[0].Malformed {
		t.Fatalf("state = %+v, want a malformed block", states[0])
	}
	if states[0].Present {
		t.Fatalf("state = %+v, want no block", states[0])
	}
}

func TestSyncRefusesTrailingAndDuplicateFences(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"trailing end marker", Block() + "\n" + EndMarker + "\n"},
		{"duplicate block", Block() + "\nhost text\n" + Block()},
		{"leading end marker", EndMarker + "\n" + Block()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ClaudeFile)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			if _, err := Sync(dir, []string{TargetClaude}); err == nil {
				t.Fatalf("Sync accepted malformed file (%s)", tc.name)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(got) != tc.content {
				t.Fatalf("file was modified on malformed input (%s)", tc.name)
			}
			states, err := Status(dir, []string{TargetClaude})
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			if !states[0].Malformed || states[0].Present {
				t.Fatalf("state = %+v, want malformed=true present=false", states[0])
			}
		})
	}
}

func TestBlockDocumentsCoreRetrievalCommands(t *testing.T) {
	block := Block()
	for _, want := range []string{
		"resource get",
		"collection list",
		"libra-skill search",
		"libra-skill script",
		"never read `~/.libra-skill`",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("Block() missing %q", want)
		}
	}
}
