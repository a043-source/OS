package store

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"oldpc2cloud/internal/modules"
)

func modulesCompat(arch string) modules.Compatibility {
	return modules.Compatibility{Architectures: []string{arch}, MinOldPC2Cloud: "0.1.0"}
}

func sampleListing(id, version string, deps ...string) Listing {
	return Listing{
		ID:            id,
		Name:          "Module " + id,
		Version:       version,
		Description:   "A module listing used by store tests.",
		Maintainer:    "OldPC2Cloud",
		Dependencies:  deps,
		Compatibility: modulesCompat("amd64"), Artifact: Artifact{
			URL:       "https://example.com/" + id + ".tar.gz",
			SHA256:    strings.Repeat("a", 64),
			SizeBytes: 1024,
		},
	}
}

func TestRawIndexURL(t *testing.T) {
	valid := []struct{ repo, path, want string }{
		{"https://github.com/owner/repo", "index.json", "https://raw.githubusercontent.com/owner/repo/HEAD/index.json"},
		{"https://github.com/owner/repo.git", "index.json", "https://raw.githubusercontent.com/owner/repo/HEAD/index.json"},
		{"https://github.com/owner/repo/", "catalog/index.json", "https://raw.githubusercontent.com/owner/repo/HEAD/catalog/index.json"},
		{"https://www.github.com/owner/repo", "my index.json", "https://raw.githubusercontent.com/owner/repo/HEAD/my%20index.json"},
		{"https://github.com/own.er/re_po-1", "/dir/index.json", "https://raw.githubusercontent.com/own.er/re_po-1/HEAD/dir/index.json"},
	}
	for _, tc := range valid {
		got, err := RawIndexURL(tc.repo, tc.path)
		if err != nil || got != tc.want {
			t.Errorf("RawIndexURL(%q, %q) = %q, %v; want %q", tc.repo, tc.path, got, err, tc.want)
		}
	}
	invalid := []struct{ repo, path string }{
		{"http://github.com/owner/repo", "index.json"},
		{"https://gitlab.com/owner/repo", "index.json"},
		{"https://github.com/owner", "index.json"},
		{"https://github.com/owner/repo/extra", "index.json"},
		{"https://github.com/own er/repo", "index.json"},
		{"https://github.com/owner/bad$repo", "index.json"},
		{"https://github.com/./repo", "index.json"},
		{"https://github.com/owner/..", "index.json"},
		{"not a url", "index.json"},
		{"https://github.com/owner/repo", ""},
		{"https://github.com/owner/repo", "../secret.json"},
		{"https://github.com/owner/repo", "dir//index.json"},
		{"https://github.com/owner/repo", "./index.json"},
	}
	for _, tc := range invalid {
		if got, err := RawIndexURL(tc.repo, tc.path); err == nil {
			t.Errorf("RawIndexURL(%q, %q) unexpectedly gave %q", tc.repo, tc.path, got)
		}
	}
}

func TestParseIndexValidation(t *testing.T) {
	valid := Index{
		SchemaVersion: 1,
		Modules: []Listing{
			sampleListing("base", "1.0.0"),
			sampleListing("app", "1.2.3", "base"),
		},
	}
	data, _ := json.Marshal(valid)
	idx, err := ParseIndex(data)
	if err != nil || len(idx.Modules) != 2 {
		t.Fatalf("ParseIndex valid = %+v, %v", idx, err)
	}
	// Config schema may contain arbitrary JSON.
	withSchema := sampleListing("schema", "1.0.0")
	withSchema.ConfigSchema = map[string]any{"type": "object", "properties": map[string]any{"port": map[string]any{"type": "number"}}}
	idx.Modules = append(idx.Modules, withSchema)
	data, _ = json.Marshal(idx)
	if parsed, err := ParseIndex(data); err != nil || len(parsed.Modules) != 3 {
		t.Errorf("index with config_schema rejected: %v", err)
	}

	if _, err := ParseIndex(append(data, []byte(" {}")...)); err == nil {
		t.Error("trailing data accepted")
	}
	if _, err := ParseIndex([]byte(`[]`)); err == nil {
		t.Error("array root accepted")
	}

	cases := []struct {
		name string
		fn   func(*Index)
	}{
		{"schema 0", func(i *Index) { i.SchemaVersion = 0 }},
		{"schema 2", func(i *Index) { i.SchemaVersion = 2 }},
		{"bad id", func(i *Index) { i.Modules[0].ID = "Bad ID" }},
		{"short id", func(i *Index) { i.Modules[0].ID = "a" }},
		{"duplicate id", func(i *Index) { i.Modules[1].ID = i.Modules[0].ID; i.Modules[1].Dependencies = nil }},
		{"empty name", func(i *Index) { i.Modules[0].Name = " " }},
		{"empty description", func(i *Index) { i.Modules[0].Description = "" }},
		{"bad version", func(i *Index) { i.Modules[0].Version = "1.0" }},
		{"no architectures", func(i *Index) { i.Modules[0].Compatibility.Architectures = nil }},
		{"bad min app", func(i *Index) { i.Modules[0].Compatibility.MinOldPC2Cloud = "x" }},
		{"bad artifact scheme", func(i *Index) { i.Modules[0].Artifact.URL = "ftp://example.com/a.tgz" }},
		{"relative artifact", func(i *Index) { i.Modules[0].Artifact.URL = "/a.tgz" }},
		{"uppercase sha", func(i *Index) { i.Modules[0].Artifact.SHA256 = strings.Repeat("A", 64) }},
		{"short sha", func(i *Index) { i.Modules[0].Artifact.SHA256 = "abc" }},
		{"zero size", func(i *Index) { i.Modules[0].Artifact.SizeBytes = 0 }},
		{"negative size", func(i *Index) { i.Modules[0].Artifact.SizeBytes = -1 }},
		{"bad dependency", func(i *Index) { i.Modules[1].Dependencies = []string{"Bad Dep"} }},
		{"self dependency", func(i *Index) { i.Modules[1].Dependencies = []string{"app"} }},
		{"duplicate dependency", func(i *Index) { i.Modules[1].Dependencies = []string{"base", "base"} }},
		{"unknown dependency", func(i *Index) { i.Modules[1].Dependencies = []string{"ghost"} }},
		{"cycle", func(i *Index) {
			i.Modules[0].Dependencies = []string{"app"}
			i.Modules[1].Dependencies = []string{"base"}
		}},
		{"three cycle", func(i *Index) {
			i.Modules = []Listing{sampleListing("one", "1.0.0", "two"), sampleListing("two", "1.0.0", "three"), sampleListing("three", "1.0.0", "one")}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := Index{SchemaVersion: 1, Modules: []Listing{sampleListing("base", "1.0.0"), sampleListing("app", "1.2.3", "base")}}
			tc.fn(&idx)
			raw, _ := json.Marshal(idx)
			if _, err := ParseIndex(raw); err == nil {
				t.Errorf("%s: invalid index accepted", tc.name)
			}
		})
	}

	// Unknown fields are rejected strictly at both levels.
	unknownRoot := []byte(`{"schema_version":1,"modules":[],"unexpected":true}`)
	if _, err := ParseIndex(unknownRoot); err == nil {
		t.Error("unknown root field accepted")
	}
	raw, _ := json.Marshal(Index{SchemaVersion: 1, Modules: []Listing{sampleListing("base", "1.0.0")}})
	unknownListing := strings.Replace(string(raw), `"maintainer":"OldPC2Cloud"`, `"maintainer":"OldPC2Cloud","unexpected":1`, 1)
	if _, err := ParseIndex([]byte(unknownListing)); err == nil {
		t.Error("unknown listing field accepted")
	}
	var nilIdx *Index
	if err := nilIdx.Validate(); err == nil {
		t.Error("nil index validated")
	}
}

func TestFetchIndexURLOverHTTP(t *testing.T) {
	idx := Index{SchemaVersion: 1, Modules: []Listing{sampleListing("base", "1.0.0")}}
	payload, _ := json.Marshal(idx)
	var sawAccept, sawUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAccept = r.Header.Get("Accept")
		sawUA = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	got, err := FetchIndexURL(context.Background(), srv.Client(), srv.URL+"/index.json")
	if err != nil || len(got.Modules) != 1 || got.Modules[0].ID != "base" {
		t.Fatalf("FetchIndexURL = %+v, %v", got, err)
	}
	if sawAccept != "application/json" || !strings.HasPrefix(sawUA, "OldPC2Cloud/") {
		t.Errorf("request headers wrong: Accept=%q UA=%q", sawAccept, sawUA)
	}

	// Non-200 response.
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()
	if _, err := FetchIndexURL(context.Background(), notFound.Client(), notFound.URL); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("404 error = %v", err)
	}

	// Oversized index.
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, MaxIndexBytes+100))
	}))
	defer big.Close()
	if _, err := FetchIndexURL(context.Background(), big.Client(), big.URL); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("oversized index error = %v", err)
	}

	// Invalid index body.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"schema_version": 99, "modules": []}`))
	}))
	defer bad.Close()
	if _, err := FetchIndexURL(context.Background(), bad.Client(), bad.URL); err == nil {
		t.Error("invalid index body accepted")
	}

	// Invalid URL never performs a request.
	if _, err := FetchIndexURL(context.Background(), srv.Client(), "://bad"); err == nil {
		t.Error("invalid URL accepted")
	}
	// FetchIndex rejects non-GitHub repositories before any network access.
	repo := Repository{URL: "https://gitlab.com/owner/repo", IndexPath: "index.json", Client: srv.Client()}
	if _, err := repo.FetchIndex(context.Background()); err == nil {
		t.Error("non-GitHub FetchIndex accepted")
	}
	// A context-cancelled request fails cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchIndexURL(ctx, srv.Client(), srv.URL); err == nil {
		t.Error("cancelled request succeeded")
	}
}

func TestResolveInstallOrder(t *testing.T) {
	idx := Index{SchemaVersion: 1, Modules: []Listing{
		sampleListing("app", "1.5.0", "runtime", "lib"),
		sampleListing("runtime", "1.0.0", "lib"),
		sampleListing("lib", "1.0.0"),
		sampleListing("other", "1.0.0"),
	}}
	ids := func(list []Listing) string {
		var out []string
		for _, l := range list {
			out = append(out, l.ID)
		}
		return strings.Join(out, ",")
	}
	got, err := idx.ResolveInstallOrder([]string{"app"}, nil)
	if err != nil {
		t.Fatalf("ResolveInstallOrder: %v", err)
	}
	if ids(got) != "lib,runtime,app" {
		t.Errorf("order = %s, want lib,runtime,app", ids(got))
	}
	// Dependencies already installed are skipped.
	got, err = idx.ResolveInstallOrder([]string{"app"}, map[string]string{"lib": "1.0.0"})
	if err != nil || ids(got) != "runtime,app" {
		t.Errorf("order with lib installed = %s, %v", ids(got), err)
	}
	// Fully installed at a satisfying version: nothing to do.
	got, err = idx.ResolveInstallOrder([]string{"app"}, map[string]string{"lib": "1.0.0", "runtime": "1.0.0", "app": "2.0.0"})
	if err != nil || len(got) != 0 {
		t.Errorf("order when up to date = %s, %v", ids(got), err)
	}
	// An installed older version is reinstalled; its deps are visited.
	got, err = idx.ResolveInstallOrder([]string{"app"}, map[string]string{"app": "1.0.0"})
	if err != nil || ids(got) != "lib,runtime,app" {
		t.Errorf("order with older app = %s, %v", ids(got), err)
	}
	// Duplicate requests are deduplicated and multiple roots work.
	got, err = idx.ResolveInstallOrder([]string{"app", "app", "other"}, nil)
	if err != nil || ids(got) != "lib,runtime,app,other" {
		t.Errorf("order with duplicates = %s, %v", ids(got), err)
	}
	if _, err := idx.ResolveInstallOrder([]string{"ghost"}, nil); err == nil {
		t.Error("unknown module accepted")
	}
	var nilIdx *Index
	if _, err := nilIdx.ResolveInstallOrder([]string{"app"}, nil); err == nil {
		t.Error("nil index accepted")
	}
	// ResolveInstallOrder detects cycles even if validation was skipped.
	cyclic := Index{SchemaVersion: 1, Modules: []Listing{sampleListing("one", "1.0.0", "two"), sampleListing("two", "1.0.0", "one")}}
	if _, err := cyclic.ResolveInstallOrder([]string{"one"}, nil); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Errorf("cycle error = %v", err)
	}
}

func TestAvailableUpdates(t *testing.T) {
	idx := Index{SchemaVersion: 1, Modules: []Listing{
		sampleListing("zeta", "2.0.0"),
		sampleListing("alpha", "1.1.0"),
		sampleListing("same", "1.0.0"),
		sampleListing("older", "1.0.0"),
		sampleListing("uninstalled", "9.0.0"),
		sampleListing("badinstalled", "2.0.0"),
	}}
	updates, err := idx.AvailableUpdates(map[string]string{
		"zeta": "1.9.9", "alpha": "1.0.0", "same": "1.0.0", "older": "2.0.0", "badinstalled": "not-semver",
	})
	if err != nil {
		t.Fatalf("AvailableUpdates: %v", err)
	}
	if len(updates) != 2 || updates[0].ID != "alpha" || updates[0].Available != "1.1.0" || updates[1].ID != "zeta" || updates[1].Installed != "1.9.9" {
		t.Errorf("updates = %+v", updates)
	}
	none, err := idx.AvailableUpdates(map[string]string{})
	if err != nil || len(none) != 0 {
		t.Errorf("no installed modules: %+v, %v", none, err)
	}
	var nilIdx *Index
	if _, err := nilIdx.AvailableUpdates(nil); err == nil {
		t.Error("nil index accepted")
	}
}
