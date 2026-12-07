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
	home := homeFolder(t)
	want := []Folder{
		{Path: filepath.Join(home, "notes"), Key: "personal", Exclude: []string{"**/drafts/**"}},
		{Path: filepath.Join(home, "src", "acme")},
		{Path: filepath.Join(home, "src", "acme", "venture"), Key: "venture"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// A table under a setting's name inside watch, as when a person puts
// model = {} below a [watch] header, would otherwise read as a relative
// watched folder called model. The error gives the setting's line.
func TestWatchSettingNameAsFolder(t *testing.T) {
	cases := []struct{ in, want string }{
		{"[watch]\n\"/a\" = {}\nmodel = {}\n", "parse global.toml: line 3: model is a setting, not a folder; move it above watch"},
		{`watch = { "/a" = {}, key = {} }`, "parse global.toml: line 1: key is a setting, not a folder; move it above watch"},
		// An entry's own model is not the stray one.
		{"watch = {\n  \"/a\" = {\n    model = \"m\",\n  },\n  model = {},\n}\n", "parse global.toml: line 5: model is a setting, not a folder; move it above watch"},
		{"model = \"m\"\n[watch]\n\"/a\" = { model = \"m\" }\nexclude = { }\n", "parse global.toml: line 4: exclude is a setting, not a folder; move it above watch"},
		{"[watch]\n[watch.include]\n", "parse global.toml: line 2: include is a setting, not a folder; move it above watch"},
		{"watch = { watch = {} }", "parse global.toml: line 1: watch is a setting, not a folder; move it above watch"},
		// watch's own line counts only for a table inside it on that line.
		{"watch = {\n  watch = {},\n}\n", "parse global.toml: line 2: watch is a setting, not a folder; move it above watch"},
		{"[watch]\n\"/a\" = {}\n[watch.watch]\n", "parse global.toml: line 3: watch is a setting, not a folder; move it above watch"},
		{"watch = {\n  \"/a\" = {}, watch = {},\n}\n", "parse global.toml: line 2: watch is a setting, not a folder; move it above watch"},
		// Text inside a quoted value doesn't count.
		{"[watch]\n\"/a\" = { exclude = [\"x, model = {\"] }\nmodel = {}\n", "parse global.toml: line 3: model is a setting, not a folder; move it above watch"},
		{"[watch]\n\"/a\" = {}\n[watch.model]\n", "parse global.toml: line 3: model is a setting, not a folder; move it above watch"},
		// A key spelled with an escape has no line the search can find, so
		// the error gives none.
		{"[watch]\n\"\\u006dodel\" = {}\n", "parse global.toml: model is a setting, not a folder; move it above watch"},
	}
	for _, c := range cases {
		_, err := ParseGlobal([]byte(c.in))
		if err == nil || err.Error() != c.want {
			t.Errorf("%q: error = %v, want %q", c.in, err, c.want)
		}
	}
}

// Only a setting's name is printed; any other key in watch that isn't a
// folder's table is still reported without its text.
func TestWatchNonSettingKeyNotPrinted(t *testing.T) {
	for _, in := range []string{
		"[watch]\n\"sk-ant-secret\" = \"x\"\n",
		"[watch]\n\"/a\" = { \"sk-ant-secret\" = {} }\n",
	} {
		_, err := ParseGlobal([]byte(in))
		if err == nil {
			t.Errorf("%q: want error", in)
			continue
		}
		if strings.Contains(err.Error(), "sk-ant") || strings.Contains(err.Error(), "is a setting") {
			t.Errorf("%q: error = %v, want one without the key's text", in, err)
		}
	}
}

func TestWatchEntryUnknownKey(t *testing.T) {
	parseFails(t, `watch = { "/a" = { kye = "k" } }`, "line 1: unknown key; did you mean key?")
	parseFails(t, "watch = {\n  \"/a\" = {},\n  \"/b\" = {\n    kye = \"k\",\n  },\n}\n", "line 4: unknown key; did you mean key?")
}

func TestWatchEntrySuggestsOnlyEntryKeys(t *testing.T) {
	// "watc" is close to a global key, "model" to a key an entry takes.
	parseFails(t, `watch = { "/a" = { watc = "k" } }`, "line 1: unknown key")
	_, err := ParseGlobal([]byte(`watch = { "/a" = { watc = "k" } }`))
	if err != nil && strings.Contains(err.Error(), "did you mean") {
		t.Errorf("an entry's unknown key got a global suggestion: %v", err)
	}
	parseFails(t, `watch = { "/a" = { modle = "m" } }`, "did you mean model?")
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

// A folder's path is quoted, and the decoder's last key then holds quotes.
// The error still gives the line and never the path or the unknown text.
func TestWatchWrongTypeInQuotedEntryGivesLine(t *testing.T) {
	cases := []struct{ in, want string }{
		{`watch = { "/secret-path" = { exclude = "drafts" } }`, "line 1"},
		{"watch = {\n  \"/a\" = {},\n  \"/secret-path\" = { exclude = 3 },\n}\n", "line 3"},
	}
	for _, c := range cases {
		_, err := ParseGlobal([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "wrong type") {
			t.Errorf("%q: error = %v, want %q and wrong type", c.in, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "secret-path") || strings.Contains(err.Error(), "drafts")) {
			t.Errorf("%q: error quotes file text: %v", c.in, err)
		}
	}
}
