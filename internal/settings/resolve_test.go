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
