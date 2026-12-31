package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newIgnoreTestTree builds a vault with two ignored directories plus
// near-miss siblings that must stay visible:
//
//	_templates/page.md, _templates/secret.md
//	node_modules/pkg/readme.md
//	_templates-extra/ok.md
//	my_templates/ok.md
//	archive/note.md
//	index.md (wikilinks [[secret]])
func newIgnoreTestTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"_templates/page.md":         "# Page template",
		"_templates/secret.md":       "# Secret template",
		"node_modules/pkg/readme.md": "# Package",
		"_templates-extra/ok.md":     "# Extra",
		"my_templates/ok.md":         "# Mine",
		"archive/note.md":            "# Note",
		"index.md":                   "# Index\n\nsee [[secret]]\n",
	}
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newIgnoreHandler(t *testing.T, dir string, ignores ...string) *fileHandler {
	t.Helper()
	ignore := ignoredDirSet(ignores)
	return &fileHandler{
		root:   dir,
		ignore: ignore,
		md:     newMarkdownConverter(dir, false, ignore),
	}
}

func treeChildNames(t *testing.T, h *fileHandler) map[string]bool {
	t.Helper()
	rec := httptest.NewRecorder()
	h.serveTreeJSON(rec, httptest.NewRequest(http.MethodGet, "/__mdview/tree.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tree.json status = %d, want 200", rec.Code)
	}
	var root treeEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &root); err != nil {
		t.Fatalf("unmarshal tree: %v", err)
	}
	names := make(map[string]bool, len(root.Children))
	for _, c := range root.Children {
		names[c.Name] = true
	}
	return names
}

func TestIgnoreHiddenFromSidebarTree(t *testing.T) {
	dir := newIgnoreTestTree(t)
	h := newIgnoreHandler(t, dir, "_templates", "NODE_MODULES")

	names := treeChildNames(t, h)
	for _, hidden := range []string{"_templates", "node_modules"} {
		if names[hidden] {
			t.Errorf("tree.json still lists ignored directory %q", hidden)
		}
	}
	// Siblings whose names merely contain an ignored name stay visible, and
	// directories not on the list (archive) are unaffected.
	for _, want := range []string{"_templates-extra", "my_templates", "archive"} {
		if !names[want] {
			t.Errorf("tree.json lost directory %q; ignore must match whole segment names only", want)
		}
	}
}

func TestIgnoreAbsentTreeUnchanged(t *testing.T) {
	dir := newIgnoreTestTree(t)
	names := treeChildNames(t, newIgnoreHandler(t, dir))
	for _, want := range []string{"_templates", "node_modules", "_templates-extra", "my_templates", "archive"} {
		if !names[want] {
			t.Errorf("without --ignore, tree.json should list %q", want)
		}
	}
}

func TestIgnoreHiddenFromTree(t *testing.T) {
	tests := []struct {
		ignore []string
		hidden []string
		shown  []string
	}{
		{[]string{"_templates"}, []string{"_templates"}, []string{"node_modules", "_templates-extra"}},
		{[]string{"_templates", "node_modules"}, []string{"_templates", "node_modules"}, []string{"_templates-extra", "my_templates"}},
		{[]string{"ARCHIVE"}, []string{"archive"}, []string{"_templates"}},
	}
	for _, tt := range tests {
		dir := newIgnoreTestTree(t)
		names := treeChildNames(t, newIgnoreHandler(t, dir, tt.ignore...))
		for _, h := range tt.hidden {
			if names[h] {
				t.Errorf("ignore %v: %q still listed", tt.ignore, h)
			}
		}
		for _, s := range tt.shown {
			if !names[s] {
				t.Errorf("ignore %v: %q disappeared", tt.ignore, s)
			}
		}
	}
}

func TestIgnoreBlocksDirectURLs(t *testing.T) {
	dir := newIgnoreTestTree(t)
	h := newIgnoreHandler(t, dir, "_templates", "node_modules")

	for _, p := range []string{
		"/_templates/",
		"/_templates/page.md",
		"/_templates/secret.md",
		"/_TEMPLATES/page.md",
		"/node_modules/",
		"/node_modules/pkg/readme.md",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
		}
	}

	// Siblings with longer names are still served.
	for _, p := range []string{"/_templates-extra/ok.md", "/my_templates/ok.md", "/archive/note.md"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, rec.Code)
		}
	}
}

func TestIgnoreHiddenFromDirectoryListing(t *testing.T) {
	dir := newIgnoreTestTree(t)
	// Remove index.md so "/" falls through to the plain directory listing.
	if err := os.Remove(filepath.Join(dir, "index.md")); err != nil {
		t.Fatal(err)
	}
	h := newIgnoreHandler(t, dir, "_templates", "node_modules")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("listing status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `href="/_templates/"`) {
		t.Error("directory listing shows ignored directory _templates/")
	}
	if strings.Contains(body, `href="/node_modules/"`) {
		t.Error("directory listing shows ignored directory node_modules/")
	}
	if !strings.Contains(body, `href="/_templates-extra/"`) || !strings.Contains(body, `href="/my_templates/"`) {
		t.Error("directory listing lost a sibling directory whose name merely contains an ignored one")
	}
}

func TestIgnoreWikilinkNotResolved(t *testing.T) {
	dir := newIgnoreTestTree(t)
	h := newIgnoreHandler(t, dir, "_templates")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.md", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /index.md = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "/_templates/secret.md") || strings.Contains(body, `href="/_templates`) {
		t.Errorf("wikilink resolved into ignored directory:\n%s", body)
	}
	if !strings.Contains(body, "[[secret]]") && !strings.Contains(body, "secret") {
		t.Errorf("wikilink target text should remain visible, got:\n%s", body)
	}

	// Same check at the converter level: without the ignore set the same
	// wikilink resolves, proving the test tree is otherwise valid.
	md := newMarkdownConverter(dir, false, nil)
	got, err := md.convert([]byte("see [[secret]]"))
	if err != nil {
		t.Fatalf("convert error: %v", err)
	}
	if !strings.Contains(got, "/_templates/secret.md") {
		t.Errorf("baseline wikilink did not resolve, got %q", got)
	}
}

func TestIgnoreBlocksSymlinkIntoIgnoredDir(t *testing.T) {
	dir := newIgnoreTestTree(t)
	if err := os.Symlink(filepath.Join(dir, "_templates", "secret.md"), filepath.Join(dir, "alias.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	h := newIgnoreHandler(t, dir, "_templates")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/alias.md", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("symlink into ignored dir = %d, want 404", rec.Code)
	}
}

func TestIgnoredDirSetNormalisation(t *testing.T) {
	if got := ignoredDirSet(nil); got != nil {
		t.Errorf("ignoredDirSet(nil) = %v, want nil", got)
	}
	if got := ignoredDirSet([]string{"", ". "}); len(got) != 0 {
		t.Errorf("ignoredDirSet(empties) = %v, want empty", got)
	}
	set := ignoredDirSet([]string{"_Templates", "node_modules.", "archive "})
	for _, name := range []string{"_templates", "_TEMPLATES", "node_modules", "node_modules.", "archive", "archive "} {
		if !isIgnoredDir(name, set) {
			t.Errorf("isIgnoredDir(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"_templates-extra", "my_templates", "notes"} {
		if isIgnoredDir(name, set) {
			t.Errorf("isIgnoredDir(%q) = true, want false", name)
		}
	}
	// The VCS policy is unchanged when --ignore is empty.
	if !isIgnoredDir(".git", nil) {
		t.Error("isIgnoredDir(.git, nil) = false, want true")
	}
	if isIgnoredDir("_templates", nil) {
		t.Error("isIgnoredDir(_templates, nil) = true, want false")
	}
}

func TestStringListFlagRepeatable(t *testing.T) {
	var got stringList
	for _, v := range []string{"_templates", "node_modules"} {
		if err := got.Set(v); err != nil {
			t.Fatalf("Set(%q): %v", v, err)
		}
	}
	if len(got) != 2 || got[0] != "_templates" || got[1] != "node_modules" {
		t.Errorf("stringList = %v, want [_templates node_modules]", got)
	}
	if s := got.String(); s != "_templates,node_modules" {
		t.Errorf("String() = %q", s)
	}
	// The values flow through the same normalisation the handler uses.
	set := ignoredDirSet(got)
	if !set["_templates"] || !set["node_modules"] {
		t.Errorf("ignoredDirSet(%v) = %v", got, set)
	}
	if fmt.Sprint(got) != "[_templates node_modules]" {
		t.Errorf("unexpected fmt rendering: %v", got)
	}
}
