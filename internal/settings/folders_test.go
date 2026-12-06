package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func homeFolder(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func watchOf(t *testing.T, toml string) []Folder {
	t.Helper()
	g, err := ParseGlobal([]byte(toml))
	if err != nil {
		t.Fatal(err)
	}
	return g.Watch
}

func parseFails(t *testing.T, toml, want string) {
	t.Helper()
	_, err := ParseGlobal([]byte(toml))
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%q: error = %v, want one containing %q", toml, err, want)
	}
}

func TestWatchListMeansEmptyEntries(t *testing.T) {
	home := filepath.Join(homeFolder(t), "a")
	list := watchOf(t, `watch = ["~/a", "/b"]`)
	table := watchOf(t, `watch = { "~/a" = {}, "/b" = {} }`)
	if want := []Folder{{Path: home}, {Path: "/b"}}; !reflect.DeepEqual(list, want) {
		t.Errorf("list = %+v, want %+v", list, want)
	}
	sorted := slices.Clone(list)
	slices.SortFunc(sorted, func(a, b Folder) int { return strings.Compare(a.Path, b.Path) })
	if !reflect.DeepEqual(table, sorted) {
		t.Errorf("table = %+v, want the list sorted by path, %+v", table, sorted)
	}
}

func TestWatchEntrySettings(t *testing.T) {
	got := watchOf(t, `watch = { "/a" = { key = "k", model = "m", include = ["i"], exclude = ["e"] } }`)
	want := []Folder{{Path: "/a", Key: "k", Model: "m", Include: []string{"i"}, Exclude: []string{"e"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestWatchInlineTableAcrossLines(t *testing.T) {
	got := watchOf(t, `key = "acme"
model = "claude-haiku-5-5"

watch = {
  "~/src/acme" = {},
  # a comment inside the braces
  "~/src/acme/venture" = { key = "venture" },
  "~/notes" = {
    key = "personal",
    exclude = ["**/drafts/**"],
  },
}
`)
	if len(got) != 3 {
		t.Fatalf("got %+v, want 3 folders", got)
	}
	for _, f := range got {
		if strings.HasSuffix(f.Path, "/notes") && (f.Key != "personal" || !reflect.DeepEqual(f.Exclude, []string{"**/drafts/**"})) {
			t.Errorf("notes = %+v", f)
		}
	}
}

func TestWatchEntryUnknownKey(t *testing.T) {
	parseFails(t, `watch = { "/a" = { kye = "k" } }`, "line 1: unknown key; did you mean key?")
	parseFails(t, "watch = {\n  \"/a\" = {},\n  \"/b\" = {\n    kye = \"k\",\n  },\n}\n", "line 4: unknown key; did you mean key?")
}

func TestWatchEntryNotATable(t *testing.T) {
	parseFails(t, "[watch]\n\"/a\" = {}\nexclude = [\"x\"]\n", "a value has the wrong type")
}

func TestWatchWrongType(t *testing.T) {
	parseFails(t, `watch = "/a"`, "watch takes a list of folders or a table of folders")
}

func TestWatchSameFolderTwice(t *testing.T) {
	home := homeFolder(t)
	for _, in := range []string{
		`watch = ["~/a", "~/a/"]`,
		`watch = ["~/a", "` + home + `/a"]`,
		`watch = { "~/a" = {}, "` + home + `/a" = {} }`,
	} {
		_, err := ParseGlobal([]byte(in))
		if err == nil || !strings.Contains(err.Error(), filepath.Join(home, "a")) || !strings.Contains(err.Error(), "more than once") {
			t.Errorf("%q: error = %v", in, err)
		}
	}
}

func TestWatchEmptyFolderSkipped(t *testing.T) {
	got := watchOf(t, `watch = ["", "/a"]`)
	if !reflect.DeepEqual(got, []Folder{{Path: "/a"}}) {
		t.Errorf("got %+v", got)
	}
}

func TestWatchEmptyKeyAndModelUnset(t *testing.T) {
	got := watchOf(t, `watch = { "/a" = { key = "", model = "" } }`)
	if !reflect.DeepEqual(got, []Folder{{Path: "/a"}}) {
		t.Errorf("got %+v", got)
	}
}

func TestWatchRelativeFolderKeptAsWritten(t *testing.T) {
	got := watchOf(t, `watch = ["src//x/"]`)
	if !reflect.DeepEqual(got, []Folder{{Path: "src//x/"}}) {
		t.Errorf("got %+v", got)
	}
}

func TestWatchPastedKeyNotQuoted(t *testing.T) {
	_, err := ParseGlobal([]byte(`watch = { "/a" = { "sk-ant-example" = "x" } }`))
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "sk-ant-example") {
		t.Errorf("error quotes the key: %v", err)
	}
}
