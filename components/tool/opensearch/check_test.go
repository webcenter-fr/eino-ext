package opensearch

import (
	"context"
	"net/http"
	"testing"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/osclient"
)

// expectedCheckComponents are the components probed by Check.
var expectedCheckComponents = []string{
	"opensearch",
	"opensearch_search",
	"opensearch_list_fields",
	"opensearch_list_log_types",
}

// assertComponents verifies that every expected component is reported once.
func assertComponents(t *testing.T, results checkup.Results) {
	t.Helper()

	if len(results) != len(expectedCheckComponents) {
		t.Fatalf("expected %d results, got %d", len(expectedCheckComponents), len(results))
	}
	for i, component := range expectedCheckComponents {
		if results[i].Component != component {
			t.Errorf("result %d: expected component %q, got %q", i, component, results[i].Component)
		}
	}
}

func TestCheckNilConfig(t *testing.T) {
	ctx := context.Background()
	results := Check(ctx, nil)

	assertComponents(t, results)
	for _, r := range results {
		if r.Status != checkup.StatusError {
			t.Errorf("expected status error for nil config, got %s for %s", r.Status, r.Component)
		}
	}
}

func TestCheckEmptyURLs(t *testing.T) {
	ctx := context.Background()
	results := Check(ctx, &osclient.Config{URLs: nil})

	assertComponents(t, results)
	for _, r := range results {
		if r.Status != checkup.StatusError {
			t.Errorf("expected status error for empty URLs, got %s for %s", r.Status, r.Component)
		}
	}
}

func TestCheckHealthy(t *testing.T) {
	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_cat/health": {status: http.StatusOK, body: `[{"status": "green"}]`},
		"/_mapping":    {status: http.StatusOK, body: logsMappingFixture},
		"/_field_caps": {status: http.StatusOK, body: logsFieldCapsFixture},
	})

	results := Check(context.Background(), &osclient.Config{URLs: []string{fake.URL}})
	assertComponents(t, results)

	for _, r := range results {
		// opensearch_search only verifies connectivity, it stays "limited".
		if r.Component == "opensearch_search" {
			continue
		}
		if r.Status != checkup.StatusOK {
			t.Errorf("expected status ok, got %s for %s (%s)", r.Status, r.Component, r.Error)
		}
	}
}

func TestCheckLimitedOnEmptyCluster(t *testing.T) {
	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_cat/health": {status: http.StatusOK, body: `[{"status": "green"}]`},
		"/_mapping":    {status: http.StatusOK, body: `{}`},
		"/_field_caps": {status: http.StatusOK, body: `{"fields": {}}`},
	})

	results := Check(context.Background(), &osclient.Config{URLs: []string{fake.URL}})
	assertComponents(t, results)

	byComponent := map[string]checkup.Result{}
	for _, r := range results {
		byComponent[r.Component] = r
	}

	if byComponent["opensearch"].Status != checkup.StatusOK {
		t.Errorf("cluster health should be ok, got %s", byComponent["opensearch"].Status)
	}
	if byComponent["opensearch_list_fields"].Status != checkup.StatusLimited {
		t.Errorf("an empty cluster should be limited, got %s", byComponent["opensearch_list_fields"].Status)
	}
	if byComponent["opensearch_list_log_types"].Status != checkup.StatusLimited {
		t.Errorf("an empty cluster should be limited, got %s", byComponent["opensearch_list_log_types"].Status)
	}
}

func TestCheckForbidden(t *testing.T) {
	fake := newFakeOpenSearch(t, map[string]fakeRoute{
		"/_cat/health": {status: http.StatusOK, body: `[{"status": "green"}]`},
		"/_mapping":    {status: http.StatusForbidden, body: `{"error": "forbidden"}`},
		"/_field_caps": {status: http.StatusForbidden, body: `{"error": "forbidden"}`},
	})

	results := Check(context.Background(), &osclient.Config{URLs: []string{fake.URL}})
	assertComponents(t, results)

	for _, r := range results {
		switch r.Component {
		case "opensearch_list_fields", "opensearch_list_log_types":
			if r.Status != checkup.StatusError {
				t.Errorf("expected status error for %s, got %s", r.Component, r.Status)
			}
		}
	}
}
