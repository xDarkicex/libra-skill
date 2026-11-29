package store

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// DefaultHydrateMaxBytes is the default byte budget for resource hydration (§6).
const DefaultHydrateMaxBytes = 64 * 1024

// ErrPathEscape is returned when a draft resource SourcePath escapes the skill directory.
var ErrPathEscape = errors.New("resource path escapes skill directory")

// ErrSectionNotFound is returned when a requested Markdown heading section does not exist.
var ErrSectionNotFound = errors.New("section not found")

// Resource hydration modes (§6).
const (
	HydrateMetadata = "metadata"
	HydratePath     = "path"
	HydrateContent  = "content"
	HydrateRange    = "range"
	HydrateSection  = "section"
)

// HydrateRequest specifies how to project a resource's descriptor or bytes.
type HydrateRequest struct {
	Mode     string
	Lines    string // "start:end" (1-based inclusive)
	Bytes    string // "start:end" (0-based half-open)
	Section  string // Markdown heading title or path
	MaxBytes int
}

// HydrateResult is the bounded projection returned by resource get / context.
type HydrateResult struct {
	Resource  model.Resource `json:"resource"`
	Mode      string         `json:"mode"`
	Path      string         `json:"path,omitempty"`
	Content   string         `json:"content,omitempty"`
	Section   string         `json:"section,omitempty"`
	StartLine int            `json:"start_line,omitempty"`
	EndLine   int            `json:"end_line,omitempty"`
	StartByte int            `json:"start_byte,omitempty"`
	EndByte   int            `json:"end_byte,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
}

// SafeResourceSource resolves a relative SourcePath strictly inside dir,
// rejecting absolute paths, .. traversal, and symlinks pointing outside dir.
func SafeResourceSource(dir string, src string) (string, error) {
	cleaned := strings.TrimSpace(src)
	if cleaned == "" || filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, src)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve skill dir: %v", ErrPathEscape, err)
	}
	candidate := filepath.Join(realDir, cleaned)
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return checkLexicalContainment(realDir, candidate, src)
		}
		return "", fmt.Errorf("%w: resolve %q: %v", ErrPathEscape, src, err)
	}
	return checkLexicalContainment(realDir, realTarget, src)
}

func checkLexicalContainment(realDir string, target string, orig string) (string, error) {
	rel, err := filepath.Rel(realDir, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, orig)
	}
	return target, nil
}

// HydrateResource projects res according to req while strictly obeying MaxBytes
// using bounded streaming reads rather than loading entire large files into memory.
func HydrateResource(dir string, res model.Resource, sourcePath string, req HydrateRequest) (*HydrateResult, error) {
	mode := normalizeHydrateMode(req)
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultHydrateMaxBytes
	}
	if mode == HydrateMetadata {
		return &HydrateResult{Resource: res, Mode: HydrateMetadata}, nil
	}
	if mode == HydratePath {
		path, err := resolveContainedResourceFile(dir, res, sourcePath)
		if err != nil {
			return nil, err
		}
		return &HydrateResult{Resource: res, Mode: HydratePath, Path: path}, nil
	}
	if ValidSHA256(res.SHA256) {
		f, err := openVerifiedObject(dir, res.SHA256)
		if err != nil {
			return nil, err
		}
		return hydrateFromOpenFile(f, res, mode, req, maxBytes)
	}
	path, err := resolveContainedResourceFile(dir, res, sourcePath)
	if err != nil {
		return nil, err
	}
	return hydrateFromFile(path, res, mode, req, maxBytes)
}

func normalizeHydrateMode(req HydrateRequest) string {
	if req.Mode != "" {
		return strings.ToLower(strings.TrimSpace(req.Mode))
	}
	if req.Section != "" {
		return HydrateSection
	}
	if req.Lines != "" || req.Bytes != "" {
		return HydrateRange
	}
	return HydrateMetadata
}

func resolveContainedResourceFile(dir string, res model.Resource, sourcePath string) (string, error) {
	if ValidSHA256(res.SHA256) {
		return objectFilePath(dir, res.SHA256)
	}
	if sourcePath == "" {
		return "", fmt.Errorf("resource %q has no stored object or working path", res.ID)
	}
	return SafeResourceSource(dir, sourcePath)
}

func hydrateFromFile(path string, res model.Resource, mode string, req HydrateRequest, maxBytes int) (*HydrateResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return hydrateFromOpenFile(f, res, mode, req, maxBytes)
}

func hydrateFromOpenFile(f *os.File, res model.Resource, mode string, req HydrateRequest, maxBytes int) (*HydrateResult, error) {
	defer f.Close()

	switch mode {
	case HydrateContent:
		return hydrateContentStream(f, res, maxBytes)
	case HydrateRange:
		return hydrateRangeStream(f, res, req, maxBytes)
	case HydrateSection:
		return hydrateSectionStream(f, res, req.Section, maxBytes)
	default:
		return nil, fmt.Errorf("unsupported hydration mode %q", mode)
	}
}

func hydrateContentStream(f *os.File, res model.Resource, maxBytes int) (*HydrateResult, error) {
	buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	text, truncated := capString(string(buf), maxBytes)
	return &HydrateResult{
		Resource:  res,
		Mode:      HydrateContent,
		Content:   text,
		StartByte: 0,
		EndByte:   len(text),
		Truncated: truncated,
	}, nil
}

func hydrateRangeStream(f *os.File, res model.Resource, req HydrateRequest, maxBytes int) (*HydrateResult, error) {
	if req.Lines != "" {
		return hydrateLineRangeStream(f, res, req.Lines, maxBytes)
	}
	if req.Bytes != "" {
		return hydrateByteRangeStream(f, res, req.Bytes, maxBytes)
	}
	return nil, fmt.Errorf("range hydration requires --lines or --bytes")
}

func hydrateByteRangeStream(f *os.File, res model.Resource, spec string, maxBytes int) (*HydrateResult, error) {
	start, end, err := parseRangeSpec(spec, 0)
	if err != nil {
		return nil, fmt.Errorf("invalid --bytes %q: %w", spec, err)
	}
	if _, err := f.Seek(int64(start), io.SeekStart); err != nil {
		return nil, err
	}
	want := end - start
	readLimit := want
	if readLimit > maxBytes+1 {
		readLimit = maxBytes + 1
	}
	buf, err := io.ReadAll(io.LimitReader(f, int64(readLimit)))
	if err != nil {
		return nil, err
	}
	text, truncated := capString(string(buf), maxBytes)
	return &HydrateResult{
		Resource:  res,
		Mode:      HydrateRange,
		Content:   text,
		StartByte: start,
		EndByte:   start + len(text),
		Truncated: truncated,
	}, nil
}

func hydrateLineRangeStream(f *os.File, res model.Resource, spec string, maxBytes int) (*HydrateResult, error) {
	start, end, err := parseRangeSpec(spec, 1)
	if err != nil {
		return nil, fmt.Errorf("invalid --lines %q: %w", spec, err)
	}
	r := bufio.NewReader(f)
	var sb strings.Builder
	lineNum, byteOffset, startByte, endLine := 1, 0, 0, start
	truncated := false
	for lineNum <= end {
		line, readErr := r.ReadString('\n')
		if len(line) > 0 && lineNum >= start {
			if sb.Len() == 0 {
				startByte = byteOffset
			}
			endLine = lineNum
			truncated = appendCapped(&sb, line, maxBytes)
			if truncated {
				break
			}
		}
		byteOffset += len(line)
		lineNum++
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	text := sb.String()
	return &HydrateResult{
		Resource:  res,
		Mode:      HydrateRange,
		Content:   text,
		StartLine: start,
		EndLine:   endLine,
		StartByte: startByte,
		EndByte:   startByte + len(text),
		Truncated: truncated,
	}, nil
}

func hydrateSectionStream(f *os.File, res model.Resource, target string, maxBytes int) (*HydrateResult, error) {
	want := normalizeHeadingMatch(target)
	if want == "" {
		return nil, fmt.Errorf("section hydration requires --section")
	}
	return scanMarkdownSection(bufio.NewReader(f), res, want, target, maxBytes)
}

type sectionScanState struct {
	stack          []string
	sb             strings.Builder
	matchedHeading string
	inSection      bool
	inFence        bool
	truncated      bool
	lineNum        int
	byteOffset     int
	startLine      int
	endLine        int
	startByte      int
}

func scanMarkdownSection(r *bufio.Reader, res model.Resource, wantLower string, origTarget string, maxBytes int) (*HydrateResult, error) {
	st := &sectionScanState{lineNum: 1}
	for {
		line, readErr := r.ReadString('\n')
		if len(line) > 0 && st.consumeLine(line, wantLower, maxBytes) {
			break
		}
		st.byteOffset += len(line)
		st.lineNum++
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	if !st.inSection {
		return nil, fmt.Errorf("%w: %q in resource %q", ErrSectionNotFound, origTarget, res.Name)
	}
	text := st.sb.String()
	return &HydrateResult{
		Resource:  res,
		Mode:      HydrateSection,
		Section:   st.matchedHeading,
		Content:   text,
		StartLine: st.startLine,
		EndLine:   st.endLine,
		StartByte: st.startByte,
		EndByte:   st.startByte + len(text),
		Truncated: st.truncated,
	}, nil
}

func (st *sectionScanState) consumeLine(line string, wantLower string, maxBytes int) bool {
	if isFenceDelimiter(line) {
		st.inFence = !st.inFence
	} else if !st.inFence {
		if stop := st.handleHeading(line, wantLower); stop {
			return true
		}
	}
	if st.inSection {
		st.endLine = st.lineNum
		st.truncated = appendCapped(&st.sb, line, maxBytes)
		return st.truncated
	}
	return false
}

func (st *sectionScanState) handleHeading(line string, wantLower string) bool {
	level, title, isH := parseHeading(line)
	if !isH {
		return false
	}
	if st.inSection {
		return true
	}
	st.stack = updateHeadingStack(st.stack, level, title)
	heading := strings.Join(st.stack, " > ")
	if matchesSectionHeading(heading, wantLower) {
		st.inSection = true
		st.matchedHeading = heading
		st.startLine = st.lineNum
		st.startByte = st.byteOffset
	}
	return false
}

func appendCapped(sb *strings.Builder, line string, maxBytes int) bool {
	if sb.Len()+len(line) <= maxBytes {
		sb.WriteString(line)
		return false
	}
	rem := maxBytes - sb.Len()
	if rem > 0 {
		cut := runeSafeCut(line, 0, rem)
		sb.WriteString(line[:cut])
	}
	return true
}

func normalizeHeadingMatch(s string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(s, "`", "")))
}

func matchesSectionHeading(heading string, wantLower string) bool {
	h := normalizeHeadingMatch(heading)
	if h == wantLower {
		return true
	}
	parts := strings.Split(h, " > ")
	return len(parts) > 0 && strings.TrimSpace(parts[len(parts)-1]) == wantLower
}

func parseRangeSpec(spec string, minStart int) (int, int, error) {
	a, b, ok := strings.Cut(strings.TrimSpace(spec), ":")
	if !ok {
		return 0, 0, fmt.Errorf("expected start:end")
	}
	start, err := strconv.Atoi(strings.TrimSpace(a))
	if err != nil || start < minStart {
		return 0, 0, fmt.Errorf("invalid start %q", a)
	}
	end, err := strconv.Atoi(strings.TrimSpace(b))
	if err != nil || end < start {
		return 0, 0, fmt.Errorf("invalid end %q", b)
	}
	return start, end, nil
}

func capString(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := runeSafeCut(s, 0, maxBytes)
	return s[:cut], true
}
