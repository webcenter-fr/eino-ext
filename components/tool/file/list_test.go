package file

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/goccy/go-json"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/workspace"
)

// newStoreFamily builds a store-backed tool family with a plain background
// context, which resolves to the optional-session fallback namespace.
func newStoreFamily(t *testing.T) ([]tool.InvokableTool, *workspace.Store) {
	t.Helper()
	store, err := workspace.NewStore(context.Background(), &workspace.Config{
		BaseDir:        t.TempDir(),
		RequireSession: false,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	tools, err := NewAllTools(context.Background(), &Config{Store: store})
	if err != nil {
		t.Fatalf("NewAllTools: %v", err)
	}
	return tools, store
}

func TestStoreInjectionSharesSessionFiles(t *testing.T) {
	tools, store := newStoreFamily(t)
	ctx := context.Background()

	seeded := map[string]string{
		"plans/plan.md":       "# Plan\nstep 1\nERROR: boom\n",
		"logs/app.log":        "INFO start\nERROR: boom\nINFO done\n",
		"analysis/report.txt": "conclusion\n",
	}
	for rel, content := range seeded {
		if _, err := store.WriteFile(ctx, rel, content, false); err != nil {
			t.Fatalf("seed %s: %v", rel, err)
		}
	}

	read := toolByName(t, tools, "file_read")
	out, err := read.InvokableRun(ctx, `{"path": "plans/plan.md"}`)
	if err != nil {
		t.Fatalf("file_read: %v", err)
	}
	var readOut ReadOutput
	if err := json.Unmarshal([]byte(out), &readOut); err != nil {
		t.Fatalf("unmarshal read output: %v", err)
	}
	if readOut.Path != "plans/plan.md" || readOut.Content != seeded["plans/plan.md"] {
		t.Fatalf("unexpected read output: %+v", readOut)
	}

	list := toolByName(t, tools, "file_list")
	out, err = list.InvokableRun(ctx, `{}`)
	if err != nil {
		t.Fatalf("file_list: %v", err)
	}
	var listOut ListOutput
	if err := json.Unmarshal([]byte(out), &listOut); err != nil {
		t.Fatalf("unmarshal list output: %v", err)
	}
	var names []string
	for _, entry := range listOut.Results {
		names = append(names, entry.Path)
	}
	if strings.Join(names, ",") != "analysis,logs,plans" {
		t.Fatalf("list results = %v", names)
	}
	if listOut.HasMore || listOut.NextOffset != 0 {
		t.Fatalf("unexpected paging: %+v", listOut)
	}

	glob := toolByName(t, tools, "file_glob")
	out, err = glob.InvokableRun(ctx, `{"pattern": "**/*.md"}`)
	if err != nil {
		t.Fatalf("file_glob: %v", err)
	}
	var globOut GlobOutput
	if err := json.Unmarshal([]byte(out), &globOut); err != nil {
		t.Fatalf("unmarshal glob output: %v", err)
	}
	if len(globOut.Results) != 1 || globOut.Results[0].Path != "plans/plan.md" {
		t.Fatalf("glob results = %+v", globOut.Results)
	}

	search := toolByName(t, tools, "file_search")
	out, err = search.InvokableRun(ctx, `{"pattern": "ERROR", "fileType": "log"}`)
	if err != nil {
		t.Fatalf("file_search: %v", err)
	}
	var searchOut SearchOutput
	if err := json.Unmarshal([]byte(out), &searchOut); err != nil {
		t.Fatalf("unmarshal search output: %v", err)
	}
	if len(searchOut.Results) != 1 || searchOut.Results[0].Path != "logs/app.log" || searchOut.Results[0].Line != 2 {
		t.Fatalf("search results = %+v", searchOut.Results)
	}
}

func TestListGlobSearchPaging(t *testing.T) {
	tools, store := newStoreFamily(t)
	ctx := context.Background()

	for _, rel := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		if _, err := store.WriteFile(ctx, rel, "content\n", false); err != nil {
			t.Fatalf("seed %s: %v", rel, err)
		}
	}

	list := toolByName(t, tools, "file_list")
	out, err := list.InvokableRun(ctx, `{"maxResults": 2}`)
	if err != nil {
		t.Fatalf("file_list: %v", err)
	}
	var page ListOutput
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !page.HasMore || page.NextOffset != 2 || !page.Truncated {
		t.Fatalf("unexpected first page: %+v", page)
	}

	out, err = list.InvokableRun(ctx, `{"maxResults": 2, "offset": 2}`)
	if err != nil {
		t.Fatalf("file_list page 2: %v", err)
	}
	var second ListOutput
	if err := json.Unmarshal([]byte(out), &second); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if second.HasMore || second.NextOffset != 0 || len(second.Results) != 2 {
		t.Fatalf("unexpected second page: %+v", second)
	}

	glob := toolByName(t, tools, "file_glob")
	out, err = glob.InvokableRun(ctx, `{"pattern": "*.txt", "maxResults": 1}`)
	if err != nil {
		t.Fatalf("file_glob: %v", err)
	}
	var globPage ListOutput
	if err := json.Unmarshal([]byte(out), &globPage); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !globPage.HasMore || globPage.NextOffset != 1 {
		t.Fatalf("unexpected glob page: %+v", globPage)
	}
}

func TestSearchToolRejectsInvalidPattern(t *testing.T) {
	tools, _ := newStoreFamily(t)
	search := toolByName(t, tools, "file_search")
	if _, err := search.InvokableRun(context.Background(), `{"pattern": "("}`); err == nil {
		t.Fatal("expected an error for an invalid RE2 pattern")
	}
	if _, err := search.InvokableRun(context.Background(), `{"pattern": ""}`); err == nil {
		t.Fatal("expected an error for an empty pattern")
	}
}

func TestListToolRejectsTraversal(t *testing.T) {
	tools, _ := newStoreFamily(t)
	list := toolByName(t, tools, "file_list")
	if _, err := list.InvokableRun(context.Background(), `{"path": "../escape"}`); err == nil || !isTraversalError(err) {
		t.Fatalf("expected traversal rejection, got %v", err)
	}
	glob := toolByName(t, tools, "file_glob")
	if _, err := glob.InvokableRun(context.Background(), `{"pattern": "*", "path": "/etc"}`); err == nil {
		t.Fatal("expected an absolute-path rejection")
	}
}

func TestStoreInjectionRejectsMixedConfig(t *testing.T) {
	store, err := workspace.NewStore(context.Background(), &workspace.Config{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if _, err := NewAllTools(context.Background(), &Config{Store: store, Workdir: t.TempDir()}); err == nil {
		t.Fatal("expected Workdir and Store to be mutually exclusive")
	}
	if _, err := NewListTool(context.Background(), nil); err == nil {
		t.Fatal("expected a validation error for a nil config")
	}
	if _, err := NewGlobTool(context.Background(), &Config{}); err == nil {
		t.Fatal("expected a validation error without Workdir or Store")
	}
}

func TestCheckWithStore(t *testing.T) {
	store, err := workspace.NewStore(context.Background(), &workspace.Config{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	results := Check(context.Background(), &Config{Store: store})
	if !results.OK() {
		t.Fatalf("check failed: %s", results.JSON(""))
	}
	for _, result := range results {
		if result.Component != "file" {
			t.Fatalf("component = %q, want file", result.Component)
		}
	}

	if Check(context.Background(), nil).OK() {
		t.Fatal("expected a failing check for a nil config")
	}
}

func TestLegacyAndStoreReadOutputsMatch(t *testing.T) {
	// The same relative path yields the same logical content in both modes.
	legacyTools, legacyCfg := newTestTools(t, nil)
	legacyRead := toolByName(t, legacyTools, "file_read")
	mustWriteFile(t, filepath.Join(testSessionDir(legacyCfg.Workdir), "same.txt"), []byte("payload"))
	legacyOut, err := legacyRead.InvokableRun(context.Background(), `{"path": "same.txt"}`)
	if err != nil {
		t.Fatalf("legacy read: %v", err)
	}

	storeTools, store := newStoreFamily(t)
	if _, err := store.WriteFile(context.Background(), "same.txt", "payload", false); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	storeRead := toolByName(t, storeTools, "file_read")
	storeOut, err := storeRead.InvokableRun(context.Background(), `{"path": "same.txt"}`)
	if err != nil {
		t.Fatalf("store read: %v", err)
	}

	var legacyDecoded, storeDecoded ReadOutput
	if err := json.Unmarshal([]byte(legacyOut), &legacyDecoded); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	if err := json.Unmarshal([]byte(storeOut), &storeDecoded); err != nil {
		t.Fatalf("unmarshal store: %v", err)
	}
	if legacyDecoded != storeDecoded {
		t.Fatalf("legacy %+v != store %+v", legacyDecoded, storeDecoded)
	}
}
