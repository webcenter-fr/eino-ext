package workspace

import (
	"context"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"emperror.dev/errors"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/cloudwego/eino/adk/filesystem"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
)

// defaultPageSize is used when a caller passes a non-positive limit.
const defaultPageSize = 100

// LsInfo implements filesystem.Backend. It returns the sorted immediate children
// of req.Path and fails with ErrResultTooLarge instead of silently truncating a
// result beyond the page limits.
func (s *Store) LsInfo(ctx context.Context, req *filesystem.LsInfoRequest) ([]filesystem.FileInfo, error) {
	if req == nil {
		return nil, errors.New("ls request must not be nil")
	}
	entries, hasMore, err := s.List(ctx, req.Path, 0, s.cfg.MaxPageEntries)
	if err != nil {
		return nil, err
	}
	if hasMore {
		return nil, errors.Wrapf(ErrResultTooLarge, "listing %q exceeds %d entries; use file_list with paging", req.Path, s.cfg.MaxPageEntries)
	}
	return entries, nil
}

// List returns one page of a directory listing, sorted by name. Returned paths
// are slash-normalized and relative to the session root.
func (s *Store) List(ctx context.Context, relPath string, offset, limit int) (entries []filesystem.FileInfo, hasMore bool, err error) {
	if offset < 0 {
		return nil, false, errors.Errorf("list offset must be >= 0, got %d", offset)
	}
	if err := s.begin(); err != nil {
		return nil, false, err
	}
	defer s.end()

	rel, err := normalizeRelPath(relPath, true)
	if err != nil {
		return nil, false, err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return nil, false, err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()

	if rel != "" {
		fi, statErr := lstatComponents(root, rel)
		if statErr != nil {
			return nil, false, statErr
		}
		if !fi.IsDir() {
			return nil, false, errors.Wrapf(ErrInvalidPath, "path %q is not a directory", rel)
		}
	}

	dirEntries, err := readDirSorted(root, rel)
	if err != nil {
		return nil, false, err
	}
	infos := make([]filesystem.FileInfo, 0, len(dirEntries))
	for _, entry := range dirEntries {
		if reservedSegments[entry.Name()] {
			continue
		}
		info, ok := entryInfo(rel, entry)
		if !ok {
			continue
		}
		infos = append(infos, info)
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return nil, false, err
	}

	page, pageHasMore, err := pageEntries(infos, offset, limit, s.cfg)
	return page, pageHasMore, err
}

// readDirSorted opens rel inside root and returns its entries sorted by name.
func readDirSorted(root *os.Root, rel string) ([]os.DirEntry, error) {
	name := rel
	if name == "" {
		name = "."
	}
	f, err := root.Open(name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errors.Wrapf(ErrNotFound, "directory %q", name)
		}
		return nil, errors.Wrapf(err, "failed to open directory %q", name)
	}
	defer func() { _ = f.Close() }()

	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to list directory %q", name)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

// entryInfo converts a directory entry into a session-relative FileInfo,
// skipping symlinks and irregular files.
func entryInfo(parent string, entry os.DirEntry) (filesystem.FileInfo, bool) {
	if entry.Type()&os.ModeSymlink != 0 {
		return filesystem.FileInfo{}, false
	}
	info, err := entry.Info()
	if err != nil {
		return filesystem.FileInfo{}, false
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return filesystem.FileInfo{}, false
	}
	return fileInfoFor(path.Join(parent, entry.Name()), info), true
}

// fileInfoFor builds the adk filesystem metadata for a session-relative path.
func fileInfoFor(rel string, info os.FileInfo) filesystem.FileInfo {
	modified := ""
	if !info.ModTime().IsZero() {
		modified = info.ModTime().UTC().Format(time.RFC3339)
	}
	return filesystem.FileInfo{
		Path:       rel,
		IsDir:      info.IsDir(),
		Size:       info.Size(),
		ModifiedAt: modified,
	}
}

// pageEntries applies offset/limit and the result byte budget to infos.
func pageEntries(infos []filesystem.FileInfo, offset, limit int, cfg Config) ([]filesystem.FileInfo, bool, error) {
	if offset >= len(infos) {
		return nil, false, nil
	}
	pageLimit := clampLimit(limit, cfg.MaxPageEntries)

	remaining := infos[offset:]
	page := make([]filesystem.FileInfo, 0, min(pageLimit, len(remaining)))
	used := 0
	for _, info := range remaining {
		if len(page) >= pageLimit {
			return page, true, nil
		}
		cost := len(info.Path) + len(info.ModifiedAt) + 32
		if used+cost > cfg.MaxResultBytes {
			if len(page) == 0 {
				return nil, false, errors.Wrapf(ErrResultTooLarge, "single entry %q does not fit in %d bytes", info.Path, cfg.MaxResultBytes)
			}
			return page, true, nil
		}
		used += cost
		page = append(page, info)
	}
	return page, false, nil
}

// clampLimit returns a safe page size: defaultPageSize for a non-positive limit,
// clamped to max.
func clampLimit(limit, max int) int {
	if limit <= 0 {
		limit = defaultPageSize
	}
	if max > 0 && limit > max {
		limit = max
	}
	return limit
}

// Read implements filesystem.Backend. It honours the 1-based line offset/limit
// semantics and returns up to MaxFileBytes; a larger file is an error rather
// than a silently partial document.
func (s *Store) Read(ctx context.Context, req *filesystem.ReadRequest) (*filesystem.FileContent, error) {
	if req == nil {
		return nil, errors.New("read request must not be nil")
	}
	if req.Offset < 0 {
		return nil, errors.Errorf("read offset must be >= 0, got %d", req.Offset)
	}
	if req.Limit < 0 {
		return nil, errors.Errorf("read limit must be >= 0, got %d", req.Limit)
	}
	if err := s.begin(); err != nil {
		return nil, err
	}
	defer s.end()

	rel, err := normalizeRelPath(req.FilePath, false)
	if err != nil {
		return nil, err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return nil, err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	content, err := s.readFullArtifact(root, rel)
	if err != nil {
		return nil, err
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return nil, err
	}
	return &filesystem.FileContent{Content: applyOffsetLimit(content, req.Offset, req.Limit)}, nil
}

// applyOffsetLimit selects a 1-based line window; a non-positive limit means the
// rest of the file.
func applyOffsetLimit(content string, offset, limit int) string {
	if offset <= 1 && limit <= 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	start := 1
	if offset > 1 {
		start = offset
	}
	if start > len(lines) {
		return ""
	}
	end := len(lines)
	if limit > 0 && start-1+limit < end {
		end = start - 1 + limit
	}
	return strings.Join(lines[start-1:end], "\n")
}

// Write implements filesystem.Backend.
func (s *Store) Write(ctx context.Context, req *filesystem.WriteRequest) error {
	if req == nil {
		return errors.New("write request must not be nil")
	}
	_, err := s.WriteFile(ctx, req.FilePath, req.Content, false)
	return err
}

// GlobInfo implements filesystem.Backend. It returns sorted recursive matches
// and fails with ErrResultTooLarge instead of silently truncating.
func (s *Store) GlobInfo(ctx context.Context, req *filesystem.GlobInfoRequest) ([]filesystem.FileInfo, error) {
	if req == nil {
		return nil, errors.New("glob request must not be nil")
	}
	entries, hasMore, err := s.Glob(ctx, req, 0, s.cfg.MaxPageEntries)
	if err != nil {
		return nil, err
	}
	if hasMore {
		return nil, errors.Wrapf(ErrResultTooLarge, "glob %q exceeds %d entries; use file_glob with paging", req.Pattern, s.cfg.MaxPageEntries)
	}
	return entries, nil
}

// Glob returns one page of the recursive matches of req.Pattern under req.Path.
// The pattern is relative to the session root and uses doublestar syntax.
func (s *Store) Glob(ctx context.Context, req *filesystem.GlobInfoRequest, offset, limit int) (entries []filesystem.FileInfo, hasMore bool, err error) {
	if req == nil {
		return nil, false, errors.New("glob request must not be nil")
	}
	if offset < 0 {
		return nil, false, errors.Errorf("glob offset must be >= 0, got %d", offset)
	}
	if !doublestar.ValidatePattern(req.Pattern) {
		return nil, false, errors.Errorf("invalid glob pattern %q", req.Pattern)
	}
	if err := s.begin(); err != nil {
		return nil, false, err
	}
	defer s.end()

	rootPath, err := normalizeRelPath(req.Path, true)
	if err != nil {
		return nil, false, err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return nil, false, err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()

	pageLimit := clampLimit(limit, s.cfg.MaxPageEntries)
	if offset > math.MaxInt-pageLimit-1 {
		return nil, false, errors.Errorf("glob offset %d is too large", offset)
	}
	matches, capped, err := globTree(ctx, root, rootPath, req.Pattern, offset+pageLimit+1)
	if err != nil {
		return nil, false, err
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return nil, false, err
	}

	page, pageHasMore, err := pageEntries(matches, offset, limit, s.cfg)
	if err != nil {
		return nil, false, err
	}
	return page, pageHasMore || capped, nil
}

// walkRootChildren visits every descendant of rel ("" means the session root
// itself) inside root in lexical order. visit receives each entry with its
// session-relative path; it may return filepath.SkipDir to skip one
// directory's children or errStopWalk to end the whole walk. Descent opens
// directories through root, so a same-session actor swapping a component for a
// symlink between the listing and the descent cannot redirect the walk outside
// the session directory (os.Root confinement; CWE-367). A directory that
// disappears or becomes unreadable mid-walk ends its subtree silently:
// discovery is best-effort and must never fail the whole page because of a
// concurrent mutation.
func walkRootChildren(ctx context.Context, root *os.Root, rel string, visit func(rel string, d os.DirEntry) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := readDirSorted(root, rel)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		childRel := path.Join(rel, entry.Name())
		if err := visit(childRel, entry); err != nil {
			if errors.Is(err, errStopWalk) {
				return err
			}
			if errors.Is(err, filepath.SkipDir) {
				continue
			}
			return err
		}
		if entry.IsDir() {
			if err := walkRootChildren(ctx, root, childRel, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// globTree walks the session directory (or the rootPath subtree) through the
// opened session root and returns up to maxMatches metadata entries whose
// session-relative path matches pattern, in lexical order. capped reports that
// more matches existed.
func globTree(ctx context.Context, root *os.Root, rootPath, pattern string, maxMatches int) (matches []filesystem.FileInfo, capped bool, err error) {
	matches = []filesystem.FileInfo{}
	visit := func(rel string, d os.DirEntry) error {
		if d.IsDir() && reservedSegments[d.Name()] {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		matched, matchErr := doublestar.Match(pattern, rel)
		if matchErr != nil {
			return matchErr
		}
		if !matched {
			return nil
		}
		if len(matches) >= maxMatches {
			capped = true
			return errStopWalk
		}
		matches = append(matches, fileInfoFor(rel, info))
		return nil
	}

	if rootPath != "" {
		fi, statErr := root.Lstat(rootPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil, false, errors.Wrapf(ErrNotFound, "glob root %q", rootPath)
			}
			return nil, false, errors.Wrapf(statErr, "failed to stat glob root %q", rootPath)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			// A symlinked root is never followed and never a match, like
			// symlinked entries inside the tree.
			return matches, false, nil
		}
		if err := visit(rootPath, fs.FileInfoToDirEntry(fi)); err != nil && !errors.Is(err, errStopWalk) {
			return nil, false, err
		}
		if !fi.IsDir() {
			return matches, capped, nil
		}
	}

	walkErr := walkRootChildren(ctx, root, rootPath, visit)
	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return nil, false, walkErr
	}
	return matches, capped, nil
}

// GrepRaw implements filesystem.Backend. It returns path/line-sorted matches and
// fails with ErrResultTooLarge beyond the page limits.
func (s *Store) GrepRaw(ctx context.Context, req *filesystem.GrepRequest) ([]filesystem.GrepMatch, error) {
	if req == nil {
		return nil, errors.New("grep request must not be nil")
	}
	matches, hasMore, truncated, _, err := s.Search(ctx, req, 0, s.cfg.MaxPageEntries)
	if err != nil {
		return nil, err
	}
	if hasMore || truncated {
		return nil, errors.Wrapf(ErrResultTooLarge, "grep %q exceeds %d matches; use file_search with paging", req.Pattern, s.cfg.MaxPageEntries)
	}
	return matches, nil
}

// Search returns one page of regex matches. It supports Go RE2, case
// insensitivity, multiline matching, path/glob/file-type filters, and
// before/after context with overlap de-duplication.
func (s *Store) Search(ctx context.Context, req *filesystem.GrepRequest, offset, limit int) (matches []filesystem.GrepMatch, hasMore, truncated bool, skippedFiles int, err error) {
	if req == nil {
		return nil, false, false, 0, errors.New("grep request must not be nil")
	}
	if offset < 0 {
		return nil, false, false, 0, errors.Errorf("search offset must be >= 0, got %d", offset)
	}
	re, err := compileGrepPattern(req)
	if err != nil {
		return nil, false, false, 0, err
	}
	if req.Glob != "" && !doublestar.ValidatePattern(req.Glob) {
		return nil, false, false, 0, errors.Errorf("invalid glob filter %q", req.Glob)
	}
	if err := s.begin(); err != nil {
		return nil, false, false, 0, err
	}
	defer s.end()

	rootPath, err := normalizeRelPath(req.Path, true)
	if err != nil {
		return nil, false, false, 0, err
	}
	segment, dir, err := s.resolveSession(ctx)
	if err != nil {
		return nil, false, false, 0, err
	}

	lock := s.acquireLock(segment, false)
	defer s.releaseLock(segment, lock, false)

	root, err := openRoot(dir, false)
	if err != nil {
		return nil, false, false, 0, err
	}
	defer func() { _ = root.Close() }()

	collector := &searchCollector{
		cfg:    s.cfg,
		limit:  clampLimit(limit, s.cfg.MaxPageEntries),
		offset: offset,
	}
	if err := s.walkSearchable(ctx, root, rootPath, req, func(rel string) error {
		return s.searchFile(root, rel, re, req, collector)
	}, &skippedFiles); err != nil {
		return nil, false, false, skippedFiles, err
	}
	if err := fileutil.TouchDir(dir); err != nil {
		return nil, false, false, skippedFiles, err
	}
	return collector.matches, collector.hasMore, collector.truncated, skippedFiles, nil
}

// compileGrepPattern validates and compiles the request pattern.
func compileGrepPattern(req *filesystem.GrepRequest) (*regexp.Regexp, error) {
	if req.Pattern == "" {
		return nil, errors.New("search pattern must not be empty")
	}
	pattern := req.Pattern
	if req.CaseInsensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid search pattern %q", req.Pattern)
	}
	return re, nil
}

// searchCollector accumulates a paged, byte-bounded set of matches.
type searchCollector struct {
	cfg       Config
	limit     int
	offset    int
	seen      int
	used      int
	matches   []filesystem.GrepMatch
	hasMore   bool
	truncated bool
	stop      bool
}

// add handles offset skipping, the entry limit, and the byte budget.
func (c *searchCollector) add(match filesystem.GrepMatch) error {
	if c.stop {
		return nil
	}
	if c.seen < c.offset {
		c.seen++
		return nil
	}
	if len(c.matches) >= c.limit {
		c.hasMore = true
		c.stop = true
		return nil
	}

	cost := len(match.Path) + len(match.Content) + 16
	if c.used+cost <= c.cfg.MaxResultBytes {
		c.used += cost
		c.seen++
		c.matches = append(c.matches, match)
		return nil
	}

	if len(c.matches) > 0 {
		c.hasMore = true
		c.stop = true
		return nil
	}

	// A single over-budget match: never clip a path, clip the content on a
	// UTF-8 boundary and defer the rest.
	budget := c.cfg.MaxResultBytes - len(match.Path) - 16
	if budget <= 0 {
		return errors.Wrapf(ErrResultTooLarge, "match path %q does not fit in %d bytes", match.Path, c.cfg.MaxResultBytes)
	}
	match.Content = clipUTF8(match.Content, budget)
	c.used = len(match.Path) + len(match.Content) + 16
	c.seen++
	c.matches = append(c.matches, match)
	c.truncated = true
	c.hasMore = true
	c.stop = true
	return nil
}

// clipUTF8 truncates s to at most maxBytes without splitting a rune.
func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// walkSearchable walks candidate files under rootPath, applying the path, glob,
// and file-type filters. It stops as soon as the collector is full. The walk
// descends through root, so it is confined to the session directory even when a
// same-session actor swaps a component for a symlink mid-walk (os.Root).
func (s *Store) walkSearchable(ctx context.Context, root *os.Root, rootPath string, req *filesystem.GrepRequest, visit func(rel string) error, skipped *int) error {
	if rootPath != "" {
		fi, statErr := root.Lstat(rootPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return errors.Wrapf(ErrNotFound, "search root %q", rootPath)
			}
			return errors.Wrapf(statErr, "failed to stat search root %q", rootPath)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			if fi.Mode().IsRegular() {
				if err := searchCandidate(fi, rootPath, req, s.cfg.MaxSearchFileBytes, visit, skipped); err != nil {
					if errors.Is(err, errStopWalk) {
						return nil
					}
					return err
				}
			}
			if !fi.IsDir() {
				return nil
			}
		} else {
			// A symlinked root is never followed and never searched.
			return nil
		}
	}

	visitEntry := func(rel string, d os.DirEntry) error {
		if d.IsDir() {
			if reservedSegments[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		return searchCandidate(info, rel, req, s.cfg.MaxSearchFileBytes, visit, skipped)
	}

	err := walkRootChildren(ctx, root, rootPath, visitEntry)
	if errors.Is(err, errStopWalk) {
		return nil
	}
	return err
}

// searchCandidate applies the search filters to one regular file and visits it
// when it is a candidate.
func searchCandidate(fi os.FileInfo, rel string, req *filesystem.GrepRequest, maxBytes int64, visit func(rel string) error, skipped *int) error {
	if !matchesSearchFilters(rel, req) {
		return nil
	}
	if fi.Size() > maxBytes {
		*skipped++
		return nil
	}
	return visit(rel)
}

// matchesSearchFilters applies the optional glob and file-type filters.
func matchesSearchFilters(rel string, req *filesystem.GrepRequest) bool {
	if req.FileType != "" {
		ext := strings.TrimPrefix(strings.ToLower(req.FileType), ".")
		if !strings.HasSuffix(strings.ToLower(rel), "."+ext) {
			return false
		}
	}
	if req.Glob == "" {
		return true
	}
	target := rel
	if !strings.Contains(req.Glob, "/") {
		target = path.Base(rel)
	}
	matched, err := doublestar.Match(req.Glob, target)
	return err == nil && matched
}

// errStopWalk ends a search walk once the page is full.
var errStopWalk = errors.New("workspace: stop walk")

// searchFile reads one candidate file and appends its matches.
func (s *Store) searchFile(root *os.Root, rel string, re *regexp.Regexp, req *filesystem.GrepRequest, collector *searchCollector) error {
	if collector.stop {
		return errStopWalk
	}

	f, err := root.Open(rel)
	if err != nil {
		return nil
	}
	data, readErr := io.ReadAll(io.LimitReader(f, s.cfg.MaxSearchFileBytes))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		return nil
	}
	if fileutil.IsBinary(data) || !utf8.Valid(data) {
		return nil
	}

	for _, match := range fileMatches(rel, string(data), re, req) {
		if err := collector.add(match); err != nil {
			return err
		}
	}
	if collector.stop {
		return errStopWalk
	}
	return nil
}

// fileMatches computes the GrepMatch entries of one file. Without context lines
// each matched line yields one entry; with context, overlapping context blocks
// are merged so no line is reported twice.
func fileMatches(rel, content string, re *regexp.Regexp, req *filesystem.GrepRequest) []filesystem.GrepMatch {
	lines := strings.Split(content, "\n")
	matchLines := matchedLines(content, lines, re, req.EnableMultiline)
	if len(matchLines) == 0 {
		return nil
	}

	before := max(req.BeforeLines, 0)
	after := max(req.AfterLines, 0)
	if before == 0 && after == 0 {
		matches := make([]filesystem.GrepMatch, 0, len(matchLines))
		for _, line := range matchLines {
			matches = append(matches, filesystem.GrepMatch{Path: rel, Line: line, Content: lines[line-1]})
		}
		return matches
	}

	ranges := contextRanges(matchLines, before, after, len(lines))
	matches := make([]filesystem.GrepMatch, 0, len(ranges))
	for _, r := range ranges {
		line := r.firstMatch
		if line < r.start || line > r.end {
			line = r.start
		}
		matches = append(matches, filesystem.GrepMatch{
			Path:    rel,
			Line:    line,
			Content: strings.Join(lines[r.start-1:r.end], "\n"),
		})
	}
	return matches
}

// matchedLines returns the sorted, de-duplicated 1-based lines that match.
func matchedLines(content string, lines []string, re *regexp.Regexp, multiline bool) []int {
	seen := make(map[int]bool)
	var matchLines []int
	addLine := func(line int) {
		if line < 1 || line > len(lines) || seen[line] {
			return
		}
		seen[line] = true
		matchLines = append(matchLines, line)
	}

	if !multiline {
		for i, line := range lines {
			if re.MatchString(line) {
				addLine(i + 1)
			}
		}
	} else {
		for _, loc := range re.FindAllStringIndex(content, -1) {
			addLine(1 + strings.Count(content[:loc[0]], "\n"))
		}
	}
	sort.Ints(matchLines)
	return matchLines
}

// lineRange is a 1-indexed inclusive block of lines.
type lineRange struct {
	start      int
	end        int
	firstMatch int
}

// contextRanges merges overlapping context windows around matched lines.
func contextRanges(matchLines []int, before, after, total int) []lineRange {
	ranges := make([]lineRange, 0, len(matchLines))
	for _, line := range matchLines {
		start := max(1, line-before)
		end := min(total, line+after)
		if n := len(ranges); n > 0 && start <= ranges[n-1].end {
			if end > ranges[n-1].end {
				ranges[n-1].end = end
			}
			continue
		}
		ranges = append(ranges, lineRange{start: start, end: end, firstMatch: line})
	}
	return ranges
}
