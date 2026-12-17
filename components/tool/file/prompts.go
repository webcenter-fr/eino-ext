package file

import _ "embed"

// The embedded tool descriptions keep prompt text out of Go source while still
// compiling it into the binary.

// ListDescription is the file_list tool description.
//
//go:embed prompts/list_description.md
var ListDescription string

// GlobDescription is the file_glob tool description.
//
//go:embed prompts/glob_description.md
var GlobDescription string

// SearchDescription is the file_search tool description.
//
//go:embed prompts/search_description.md
var SearchDescription string
