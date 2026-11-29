package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// MaxChunkBytes is the deterministic cap for one searchable resource chunk (§6).
const MaxChunkBytes = 4096

// ErrObjectIntegrity reports a missing, symlinked, or hash-mismatched object.
var ErrObjectIntegrity = errors.New("object integrity check failed")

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
	target, err := ensureObjectParent(dir, hash)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); err == nil {
		file, err := openVerifiedObject(dir, hash)
		if err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", fmt.Errorf("close existing object %s: %w", hash, err)
		}
		return hash, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect object %s: %w", hash, err)
	}
	if err := writeFileAtomic(target, data); err != nil {
		return "", fmt.Errorf("store object %s: %w", hash, err)
	}
	return hash, nil
}

// GetObject reads an immutable object from dir and verifies its SHA-256.
func GetObject(dir string, hash string) ([]byte, error) {
	file, err := openObjectFile(dir, hash)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("%w: object %s failed SHA-256 verification", ErrObjectIntegrity, hash)
	}
	return data, nil
}

func ensureObjectParent(dir string, hash string) (string, error) {
	if !ValidSHA256(hash) {
		return "", fmt.Errorf("%w: %q", ErrInvalidHash, hash)
	}
	root, err := resolveObjectRoot(dir)
	if err != nil {
		return "", err
	}
	current := root
	for _, part := range []string{ObjectsDir, ObjectsSHA256Dir, hash[:2]} {
		current = filepath.Join(current, part)
		if err := ensureObjectDirectory(current); err != nil {
			return "", err
		}
	}
	return filepath.Join(current, hash), nil
}

func resolveObjectRoot(dir string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve object root: %v", ErrObjectIntegrity, err)
	}
	return root, nil
}

func ensureObjectDirectory(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if mkdirErr := os.Mkdir(path, 0o755); mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
			return fmt.Errorf("create object directory %q: %w", path, mkdirErr)
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return fmt.Errorf("inspect object directory %q: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: unsafe object directory %q", ErrObjectIntegrity, path)
	}
	return nil
}

func objectFilePath(dir string, hash string) (string, error) {
	if !ValidSHA256(hash) {
		return "", fmt.Errorf("%w: %q", ErrInvalidHash, hash)
	}
	root, err := resolveObjectRoot(dir)
	if err != nil {
		return "", err
	}
	current := root
	parts := []string{ObjectsDir, ObjectsSHA256Dir, hash[:2], hash}
	for i, part := range parts {
		current = filepath.Join(current, part)
		if err := validateObjectPathComponent(current, i < len(parts)-1); err != nil {
			return "", err
		}
	}
	return current, nil
}

func validateObjectPathComponent(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: inspect object path %q: %v", ErrObjectIntegrity, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink in object path %q", ErrObjectIntegrity, path)
	}
	if directory && !info.IsDir() {
		return fmt.Errorf("%w: non-directory in object path %q", ErrObjectIntegrity, path)
	}
	if !directory && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: object is not a regular file %q", ErrObjectIntegrity, path)
	}
	return nil
}

func openObjectFile(dir string, hash string) (*os.File, error) {
	path, err := objectFilePath(dir, hash)
	if err != nil {
		return nil, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect object %q: %v", ErrObjectIntegrity, hash, err)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	if err := verifyOpenedObject(file, before, hash); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func verifyOpenedObject(file *os.File, before os.FileInfo, hash string) error {
	after, err := file.Stat()
	if err != nil {
		return fmt.Errorf("%w: stat object %q: %v", ErrObjectIntegrity, hash, err)
	}
	if !os.SameFile(before, after) || !after.Mode().IsRegular() {
		return fmt.Errorf("%w: object changed while opening %q", ErrObjectIntegrity, hash)
	}
	return nil
}

func openVerifiedObject(dir string, hash string) (*os.File, error) {
	file, err := openObjectFile(dir, hash)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("read object %s for verification: %w", hash, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		_ = file.Close()
		return nil, fmt.Errorf("%w: object %s failed SHA-256 verification", ErrObjectIntegrity, hash)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("rewind object %s: %w", hash, err)
	}
	return file, nil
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
