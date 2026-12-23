package opensearch

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// fakeRoute is a canned HTTP response served for a path suffix.
type fakeRoute struct {
	status int
	body   string
}

// fakeOpenSearch is an httptest server that answers like OpenSearch, routing
// requests on their path suffix, and records every request it receives so tests
// can assert on the searched indices and on the request bodies.
type fakeOpenSearch struct {
	*httptest.Server

	mu     sync.Mutex
	routes map[string]fakeRoute
	paths  []string
	bodies map[string][]string
}

// newFakeOpenSearch starts a fake OpenSearch server. routes maps a path suffix
// (e.g. "/_mapping" or "/_search/point_in_time") to its canned response; the
// longest matching suffix wins, unmatched paths return 404.
func newFakeOpenSearch(t *testing.T, routes map[string]fakeRoute) *fakeOpenSearch {
	t.Helper()

	fake := &fakeOpenSearch{
		routes: routes,
		bodies: map[string][]string{},
	}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := ""
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
		}

		suffix := fake.matchRoute(r.URL.Path)

		fake.mu.Lock()
		fake.paths = append(fake.paths, r.URL.Path)
		if suffix != "" {
			fake.bodies[suffix] = append(fake.bodies[suffix], body)
		}
		fake.mu.Unlock()

		if suffix == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fake.routes[suffix].status)
		_, _ = w.Write([]byte(fake.routes[suffix].body))
	}))
	t.Cleanup(fake.Close)

	return fake
}

// matchRoute returns the longest registered suffix matching path, or "".
func (f *fakeOpenSearch) matchRoute(path string) string {
	best := ""
	for suffix := range f.routes {
		if strings.HasSuffix(path, suffix) && len(suffix) > len(best) {
			best = suffix
		}
	}
	return best
}

// requestedPaths returns the request paths received so far.
func (f *fakeOpenSearch) requestedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.paths...)
}

// requestBodies returns the bodies received for a route suffix.
func (f *fakeOpenSearch) requestBodies(suffix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.bodies[suffix]...)
}

// readStream drains a string stream and returns its items and the first error.
func readStream(t *testing.T, stream *schema.StreamReader[string]) ([]string, error) {
	t.Helper()

	var (
		items   []string
		firstEr error
	)
	for {
		chunk, err := stream.Recv()
		if err != nil {
			if err != io.EOF {
				firstEr = err
			}
			break
		}
		items = append(items, chunk)
	}
	return items, firstEr
}
