package settings

import (
	"slices"
	"testing"

	"westarete.com/catalog/internal/model"
)

const exampleGlobal = `
key = "acme"
exclude = ["**/drafts/**"]

[watch]
"/s/acme" = { exclude = ["private/**"] }
"/s/acme/venture" = { key = "venture", include = ["**/*.html"] }
`

func parseExample(t *testing.T) Global {
	t.Helper()
	g, err := ParseGlobal([]byte(exampleGlobal))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestResolveNestedFolderOverridesKey(t *testing.T) {
	r := Resolve(parseExample(t), "/s/acme/venture/site", Catalog{})
	if r.KeyName != "venture" || r.Model != "claude-haiku-5-5" || r.Owner != "/s/acme/venture" {
		t.Errorf("Resolve = %+v", r)
	}
}

func TestResolveTopLevelKey(t *testing.T) {
	r := Resolve(parseExample(t), "/s/acme/website", Catalog{})
	if r.KeyName != "acme" || r.Owner != "/s/acme" {
		t.Errorf("Resolve = %+v", r)
	}
}

func TestResolveDefaults(t *testing.T) {
	r := Resolve(Global{}, "/s/x", Catalog{})
	if r.KeyName != "default" || r.Model != "claude-haiku-5-5" || r.Owner != "" {
		t.Errorf("Resolve = %+v", r)
	}
}

func TestResolveModelFromInnermostLevel(t *testing.T) {
	g := Global{Model: "top", Watch: []Folder{{Path: "/s", Model: "outer"}, {Path: "/s/a", Model: "inner"}, {Path: "/s/a/b"}}}
	if got := Resolve(g, "/s/a/b/c", Catalog{}).Model; got != "inner" {
		t.Errorf("Model = %q, want inner", got)
	}
}

func TestResolveListsAddUp(t *testing.T) {
	g := Global{
		Exclude: []string{"top"},
		Watch: []Folder{
			// Listed innermost first to show that Resolve orders them.
			{Path: "/s/a", Exclude: []string{"inner"}},
			{Path: "/s", Exclude: []string{"outer"}},
		},
	}
	r := Resolve(g, "/s/a/c", Catalog{Exclude: []string{"catalog"}})
	var globs []string
	for _, p := range r.Exclude {
		globs = append(globs, p.Glob)
	}
	want := append(slices.Clone(BuiltinExclude), "top", "outer", "inner", "catalog")
	if !slices.Equal(globs, want) {
		t.Errorf("exclude globs = %v, want %v", globs, want)
	}
}

func TestResolveFolderPatternPrefix(t *testing.T) {
	g := Global{Exclude: []string{"top/**"}, Watch: []Folder{{Path: "/n", Exclude: []string{"journal/private/**"}}}}
	r := Resolve(g, "/n/journal", Catalog{})
	want := model.Pattern{Glob: "journal/private/**", Prefix: "journal"}
	if !slices.Contains(r.Exclude, want) {
		t.Errorf("Exclude = %v, want it to hold %v", r.Exclude, want)
	}
	if top := (model.Pattern{Glob: "top/**"}); !slices.Contains(r.Exclude, top) {
		t.Errorf("Exclude = %v, want it to hold %v", r.Exclude, top)
	}
	if got := Resolve(g, "/n", Catalog{}); !slices.Contains(got.Exclude, model.Pattern{Glob: "journal/private/**"}) {
		t.Errorf("a catalog at the watched folder got prefix: %v", got.Exclude)
	}
}

func TestResolveNoContainingFolder(t *testing.T) {
	r := Resolve(parseExample(t), "/elsewhere", Catalog{})
	if r.Owner != "" || r.KeyName != "acme" {
		t.Errorf("Resolve = %+v", r)
	}
}

// specExample is the example global.toml from the design.
const specExample = `
key = "acme"
model = "claude-haiku-5-5"

watch = {
  "/s/acme" = {},
  "/s/acme/venture" = { key = "venture" },
  "/s/personal" = { key = "personal" },
  "/notes" = { key = "personal", exclude = ["**/drafts/**"] },
}
`

func TestKeysInUse(t *testing.T) {
	g, err := ParseGlobal([]byte(specExample))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := KeysInUse(g), []string{"acme", "personal", "venture"}; !slices.Equal(got, want) {
		t.Errorf("KeysInUse = %v, want %v", got, want)
	}
	if got := KeysInUse(Global{Key: "acme"}); len(got) != 0 {
		t.Errorf("KeysInUse with no watched folders = %v, want none", got)
	}
}

func TestKeysInUseLeavesOutTopLevelKeyNoFolderTakes(t *testing.T) {
	g := Global{Key: "acme", Watch: []Folder{{Path: "/s/a", Key: "one"}, {Path: "/s/b", Key: "two"}}}
	if got, want := KeysInUse(g), []string{"one", "two"}; !slices.Equal(got, want) {
		t.Errorf("KeysInUse = %v, want %v", got, want)
	}
}

// A folder inside another takes its key from the folder around it, not
// from the top level, and the default name stands in when nothing sets one.
func TestKeysInUseFollowsEachFoldersChain(t *testing.T) {
	g := Global{Watch: []Folder{{Path: "/s", Key: "outer"}, {Path: "/s/a"}, {Path: "/t"}, {Path: "rel", Key: "skipped"}}}
	if got, want := KeysInUse(g), []string{"default", "outer"}; !slices.Equal(got, want) {
		t.Errorf("KeysInUse = %v, want %v", got, want)
	}
}

func TestFoldersAsking(t *testing.T) {
	g, err := ParseGlobal([]byte(specExample))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		folders  []string
		topLevel bool
	}{
		{"personal", []string{"/notes", "/s/personal"}, false},
		{"venture", []string{"/s/acme/venture"}, false},
		{"acme", nil, true},
		{"unused", nil, false},
	} {
		folders, topLevel := FoldersAsking(g, tt.name)
		if !slices.Equal(folders, tt.folders) || topLevel != tt.topLevel {
			t.Errorf("FoldersAsking(%q) = %v, %v; want %v, %v", tt.name, folders, topLevel, tt.folders, tt.topLevel)
		}
	}
}

// A folder that sets the same name as the top level asks for it itself, and
// a folder with a relative path asks for nothing, since it's never crawled.
func TestFoldersAskingSetsAndSkips(t *testing.T) {
	g := Global{Key: "acme", Watch: []Folder{{Path: "/s/b", Key: "acme"}, {Path: "/s/a"}, {Path: "rel", Key: "acme"}}}
	folders, topLevel := FoldersAsking(g, "acme")
	if !slices.Equal(folders, []string{"/s/b"}) || !topLevel {
		t.Errorf("FoldersAsking = %v, %v; want [/s/b], true", folders, topLevel)
	}
}

func TestContainingIgnoresSiblingPrefix(t *testing.T) {
	g := Global{Watch: []Folder{{Path: "/s/a"}}}
	if got := Containing(g, "/s/ab"); len(got) != 0 {
		t.Errorf("Containing = %v", got)
	}
}

func TestContainingIgnoresRelativeFolder(t *testing.T) {
	g := Global{Watch: []Folder{{Path: "s"}, {Path: "."}}}
	if got := Containing(g, "/s/a"); len(got) != 0 {
		t.Errorf("Containing = %v", got)
	}
}

// A relative watched folder is a config error the daemon reports; it takes
// part in no resolution, key list, or question about who asks for a key.
func TestRelativeWatchedFolderIsLeftOut(t *testing.T) {
	g := Global{Watch: []Folder{{Path: "docs", Key: "rel"}, {Path: "/s/acme", Key: "abs"}}}

	if got := Containing(g, "/s/acme/docs"); len(got) != 1 || got[0].Path != "/s/acme" {
		t.Errorf("Containing = %v, want only /s/acme", got)
	}
	if got, want := KeysInUse(g), []string{"abs"}; !slices.Equal(got, want) {
		t.Errorf("KeysInUse = %v, want %v", got, want)
	}
	if folders, _ := FoldersAsking(g, "rel"); len(folders) != 0 {
		t.Errorf("FoldersAsking(rel) = %v, want none", folders)
	}
}
