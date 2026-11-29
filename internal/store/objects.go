package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// MaxChunkBytes is the deterministic cap for one searchable resource chunk (§6).
const MaxChunkBytes = 4096

// ObjectPath returns the canonical path for a sha256 object under dir.
// It rejects malformed hashes so path traversal is impossible.
func ObjectPath(dir string, hash string) (string, error) {
	if !ValidSHA256(hash) {
		return "", fmt.Errorf("%w: %q", ErrInvalidHash, hash)
	}
	return filepath.Join(dir, ObjectsDir, ObjectsSHA256Dir, hash[:2], hash), nil
}

// ValidSHA256 reports whether hash is a 64-character lowercase hex digest.
func ValidSHA256(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// PutObject stores data in the content-addressed object store and returns
// its lowercase hex SHA-256 digest. Existing objects are deduplicated.
func PutObject(dir string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	target, err := ObjectPath(dir, hash)
	if err != nil {
		return "", err
	}
	if fileExists(target) {
		return hash, nil
	}
	if err := writeFileAtomic(target, data); err != nil {
		return "", fmt.Errorf("store object %s: %w", hash, err)
	}
	return hash, nil
}

// GetObject reads an immutable object from dir and verifies its SHA-256.
func GetObject(dir string, hash string) ([]byte, error) {
	target, err := ObjectPath(dir, hash)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("object %s failed integrity check", hash)
	}
	return data, nil
}

// IsSearchableMediaType reports whether a resource media type is eligible for
// resource_chunks extraction (§6).
func IsSearchableMediaType(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mediaType, ";")[0]))
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/yaml", "application/x-yaml", "":
		return true
	}
	return false
}

// ChunkResource deterministically splits an indexed text or Markdown resource
// into bounded ResourceChunks with line and byte offsets (§6).
func ChunkResource(res model.Resource, data []byte) []model.ResourceChunk {
	if !res.Indexed || len(data) == 0 || !IsSearchableMediaType(res.MediaType) {
		return nil
	}
	if isMarkdownResource(res) {
		return chunkMarkdown(res, string(data))
	}
	return chunkPlainText(res, string(data))
}

func isMarkdownResource(res model.Resource) bool {
	mt := strings.ToLower(res.MediaType)
	if strings.Contains(mt, "markdown") {
		return true
	}
	lower := strings.ToLower(res.Name)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}

type textLine struct {
	text      string
	lineNum   int
	startByte int
	endByte   int
}

func splitLinesWithOffsets(content string) []textLine {
	var lines []textLine
	pos := 0
	lineNum := 1
	for pos < len(content) {
		nl := strings.IndexByte(content[pos:], '\n')
		end := len(content)
		if nl >= 0 {
			end = pos + nl + 1
		}
		lines = append(lines, textLine{
			text:      content[pos:end],
			lineNum:   lineNum,
			startByte: pos,
			endByte:   end,
		})
		pos = end
		lineNum++
	}
	return lines
}

type mdSection struct {
	heading string
	lines   []textLine
}

func chunkMarkdown(res model.Resource, content string) []model.ResourceChunk {
	sections := splitMarkdownSections(splitLinesWithOffsets(content))
	var chunks []model.ResourceChunk
	for _, sec := range sections {
		chunks = appendWindowedChunks(chunks, res, sec.heading, sec.lines)
	}
	return chunks
}

func splitMarkdownSections(lines []textLine) []mdSection {
	var sections []mdSection
	var stack []string
	current := mdSection{heading: ""}
	inFence := false

	for _, line := range lines {
		if isFenceDelimiter(line.text) {
			inFence = !inFence
			current.lines = append(current.lines, line)
			continue
		}
		if !inFence {
			if level, title, ok := parseHeading(line.text); ok {
				if len(current.lines) > 0 {
					sections = append(sections, current)
				}
				stack = updateHeadingStack(stack, level, title)
				current = mdSection{heading: strings.Join(stack, " > "), lines: []textLine{line}}
				continue
			}
		}
		current.lines = append(current.lines, line)
	}
	if len(current.lines) > 0 {
		sections = append(sections, current)
	}
	return sections
}

func isFenceDelimiter(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

func parseHeading(line string) (int, string, bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	title := strings.TrimSpace(trimmed[level+1:])
	if title == "" {
		return 0, "", false
	}
	return level, title, true
}

func updateHeadingStack(stack []string, level int, title string) []string {
	if level-1 < len(stack) {
		stack = stack[:level-1]
	}
	return append(stack, title)
}

func chunkPlainText(res model.Resource, content string) []model.ResourceChunk {
	return appendWindowedChunks(nil, res, "", splitLinesWithOffsets(content))
}

func appendWindowedChunks(chunks []model.ResourceChunk, res model.Resource, section string, lines []textLine) []model.ResourceChunk {
	expanded := expandOversizedLines(lines)
	if len(expanded) == 0 {
		return chunks
	}
	var buf strings.Builder
	startIdx := 0
	for i, line := range expanded {
		if buf.Len() > 0 && buf.Len()+len(line.text) > MaxChunkBytes {
			chunks = append(chunks, makeChunk(res, len(chunks), section, expanded[startIdx:i], buf.String()))
			buf.Reset()
			startIdx = i
		}
		buf.WriteString(line.text)
	}
	if buf.Len() > 0 {
		chunks = append(chunks, makeChunk(res, len(chunks), section, expanded[startIdx:], buf.String()))
	}
	return chunks
}

// expandOversizedLines deterministically sub-splits any single line longer than
// MaxChunkBytes on UTF-8 rune boundaries so no emitted chunk ever exceeds the cap.
func expandOversizedLines(lines []textLine) []textLine {
	out := make([]textLine, 0, len(lines))
	for _, line := range lines {
		if len(line.text) <= MaxChunkBytes {
			out = append(out, line)
			continue
		}
		out = append(out, splitOversizedLine(line)...)
	}
	return out
}

func splitOversizedLine(line textLine) []textLine {
	var parts []textLine
	text := line.text
	offset := 0
	for offset < len(text) {
		end := runeSafeCut(text, offset, MaxChunkBytes)
		parts = append(parts, textLine{
			text:      text[offset:end],
			lineNum:   line.lineNum,
			startByte: line.startByte + offset,
			endByte:   line.startByte + end,
		})
		offset = end
	}
	return parts
}

func runeSafeCut(s string, start int, maxLen int) int {
	end := start + maxLen
	if end >= len(s) {
		return len(s)
	}
	for end > start && !utf8.RuneStart(s[end]) {
		end--
	}
	if end == start {
		_, size := utf8.DecodeRuneInString(s[start:])
		return start + size
	}
	return end
}

func makeChunk(res model.Resource, idx int, section string, lines []textLine, content string) model.ResourceChunk {
	first := lines[0]
	last := lines[len(lines)-1]
	return model.ResourceChunk{
		ID:           fmt.Sprintf("%s#%d", res.ID, idx),
		ResourceID:   res.ID,
		ResourceName: res.Name,
		SHA256:       res.SHA256,
		ChunkIndex:   idx,
		Section:      section,
		StartLine:    first.lineNum,
		EndLine:      last.lineNum,
		StartByte:    first.startByte,
		EndByte:      last.endByte,
		Content:      content,
	}
}
