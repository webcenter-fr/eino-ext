package file

import (
	"emperror.dev/errors"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/goccy/go-json"
)

// ListEntry is one file or directory in a list or glob result.
type ListEntry struct {
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}

// ListOutput is the JSON result of file_list and file_glob.
type ListOutput struct {
	Results    []ListEntry `json:"results"`
	HasMore    bool        `json:"hasMore"`
	NextOffset int         `json:"nextOffset"`
	Truncated  bool        `json:"truncated,omitempty"`
}

// GlobOutput is the JSON result of file_glob.
type GlobOutput = ListOutput

// SearchMatch is one content match returned by file_search.
type SearchMatch struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Content string `json:"content"`
}

// SearchOutput is the JSON result of file_search.
type SearchOutput struct {
	Results      []SearchMatch `json:"results"`
	HasMore      bool          `json:"hasMore"`
	NextOffset   int           `json:"nextOffset"`
	Truncated    bool          `json:"truncated,omitempty"`
	SkippedFiles int           `json:"skippedFiles,omitempty"`
}

// toListEntries converts workspace file metadata to the shared list schema.
func toListEntries(infos []filesystem.FileInfo) []ListEntry {
	entries := make([]ListEntry, 0, len(infos))
	for _, info := range infos {
		entries = append(entries, ListEntry{
			Path:       info.Path,
			IsDir:      info.IsDir,
			Size:       info.Size,
			ModifiedAt: info.ModifiedAt,
		})
	}
	return entries
}

// toSearchMatches converts workspace grep matches to the shared search schema.
func toSearchMatches(matches []filesystem.GrepMatch) []SearchMatch {
	results := make([]SearchMatch, 0, len(matches))
	for _, match := range matches {
		results = append(results, SearchMatch{
			Path:    match.Path,
			Line:    match.Line,
			Content: match.Content,
		})
	}
	return results
}

// pageNextOffset returns the offset to send for the next page, and 0 when the
// current page is the last one.
func pageNextOffset(offset, returned int, hasMore bool) int {
	if !hasMore {
		return 0
	}
	return offset + returned
}

// marshalPage encodes a paginated output.
func marshalPage(output any) (string, error) {
	encoded, err := json.Marshal(output)
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal output")
	}
	return string(encoded), nil
}
