package agentdocs

import (
	"os"
	"strings"
	"testing"
	"testing/quick"
)

// writeFile writes a file for a property test.
func writeFile(path string, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

// readFile reads a file for a property test.
func readFile(path string) string {
	content, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(content)
}

// TestPropertySyncingTwiceChangesNothing checks that the managed block is
// idempotent.
//
// The block is written into a file that belongs to the host, and a host may
// run the sync as often as it likes: the second run must not change the
// file.
func TestPropertySyncingTwiceChangesNothing(t *testing.T) {
	property := func(surrounding string) bool {
		dir := t.TempDir()
		path := dir + "/" + ClaudeFile
		if err := writeFile(path, surrounding); err != nil {
			return false
		}
		if _, err := Sync(dir, []string{TargetClaude}); err != nil {
			return false
		}
		first := readFile(path)
		if _, err := Sync(dir, []string{TargetClaude}); err != nil {
			return false
		}
		return first == readFile(path)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyTheSurroundingTextSurvives checks that the text around the
// block is never touched.
//
// The file belongs to the host; only the fenced block belongs to
// libra-skill.
func TestPropertyTheSurroundingTextSurvives(t *testing.T) {
	property := func(surrounding string) bool {
		dir := t.TempDir()
		path := dir + "/" + ClaudeFile
		if err := writeFile(path, surrounding); err != nil {
			return false
		}
		if _, err := Sync(dir, []string{TargetClaude}); err != nil {
			return false
		}
		content := readFile(path)
		if !strings.Contains(content, surrounding) {
			return false
		}
		return strings.Contains(content, BeginMarker) && strings.Contains(content, EndMarker)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}
