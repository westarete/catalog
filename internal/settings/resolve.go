package settings

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"westarete.com/catalog/internal/model"
)

// Resolved holds the settings that apply to one catalog after the levels
// combine.
type Resolved struct {
	// KeyName names the API key in keys.toml, and Model the model, that the
	// innermost level setting them asks for.
	KeyName, Model string
	// Owner is the innermost watched folder that contains the catalog, or ""
	// if none does.
	Owner string
	// Include and Exclude add up across the levels. Each pattern matches
	// from the folder its setting belongs to.
	Include, Exclude []model.Pattern
}

// Resolve works out the settings for the catalog in dir, an absolute folder.
// The levels, from outermost to innermost, are the built-in defaults, the top
// level of global.toml, each watched folder that contains dir, and the
// catalog's own config.toml. KeyName and Model come from the innermost level
// that sets them. Patterns add up, so a file is read if it matches an include
// pattern and no exclude pattern: an inner level can add to what an outer
// level excluded but never undo it.
//
// A pattern in a watched folder's entry matches from that folder, so
// Resolve gives it the path from the folder to dir as its Prefix. All other
// patterns match from dir.
func Resolve(g Global, dir string, c Catalog) Resolved {
	r := Resolved{KeyName: DefaultKeyName, Model: defaultModel}
	include := model.Patterns(slices.Concat(BuiltinInclude, g.Include))
	exclude := model.Patterns(slices.Concat(BuiltinExclude, g.Exclude))
	r.setKeyAndModel(g.Key, g.Model)
	for _, f := range Containing(g, dir) {
		r.Owner = f.Path
		r.setKeyAndModel(f.Key, f.Model)
		prefix := folderPrefix(f.Path, dir)
		include = append(include, prefixed(f.Include, prefix)...)
		exclude = append(exclude, prefixed(f.Exclude, prefix)...)
	}
	r.Include = append(include, model.Patterns(c.Include)...)
	r.Exclude = append(exclude, model.Patterns(c.Exclude)...)
	return r
}

// setKeyAndModel sets the key name and the model that a level of settings
// sets, keeping r's for each one the level leaves empty.
func (r *Resolved) setKeyAndModel(keyName, modelName string) {
	if keyName != "" {
		r.KeyName = keyName
	}
	if modelName != "" {
		r.Model = modelName
	}
}

// KeysInUse returns the sorted, distinct names of the keys the watched
// folders in g ask for, each by its own key or the one it takes from a level
// above. A folder with a relative path asks for nothing, since the crawl
// skips it. The top level's key is in use only if a folder takes it.
func KeysInUse(g Global) []string {
	var names []string
	for _, f := range g.Watch {
		if filepath.IsAbs(f.Path) {
			name, _ := keyNameFor(g, f.Path)
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// FoldersAsking returns the watched folders in g that set the key called
// name themselves, sorted, and whether any folder takes name from the top
// level of global.toml. Like KeysInUse, it skips folders with relative
// paths.
func FoldersAsking(g Global, name string) (folders []string, topLevel bool) {
	for _, f := range g.Watch {
		if !filepath.IsAbs(f.Path) {
			continue
		}
		if f.Key == name {
			folders = append(folders, f.Path)
		}
		if got, fromTop := keyNameFor(g, f.Path); fromTop && got == name {
			topLevel = true
		}
	}
	slices.Sort(folders)
	return folders, topLevel
}

// keyNameFor returns the name of the key for dir: the key of the innermost
// watched folder containing dir that sets one, or else the top level's, and
// whether it came from the top level.
func keyNameFor(g Global, dir string) (name string, fromTopLevel bool) {
	name, fromTopLevel = g.KeyName(), true
	for _, f := range Containing(g, dir) {
		if f.Key != "" {
			name, fromTopLevel = f.Key, false
		}
	}
	return name, fromTopLevel
}

// Containing returns the watched folders in g that contain dir, an absolute
// folder, outermost first. A folder with a relative path contains no
// absolute folder, since IsWithin can't relate the two: the crawl reports
// it as a config error and finds no catalogs in it.
func Containing(g Global, dir string) []Folder {
	var found []Folder
	for _, f := range g.Watch {
		if IsWithin(dir, f.Path) {
			found = append(found, f)
		}
	}
	// Folders that contain the same dir are nested, so the outer one has
	// the shorter path.
	slices.SortStableFunc(found, func(a, b Folder) int {
		return cmp.Compare(len(filepath.Clean(a.Path)), len(filepath.Clean(b.Path)))
	})
	return found
}

// IsWithin reports whether folder is root or inside it, comparing the
// cleaned paths by component rather than by string prefix.
func IsWithin(folder, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(folder))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// folderPrefix returns the slash path from folder to dir, or "" if they are
// the same folder.
func folderPrefix(folder, dir string) string {
	rel, err := filepath.Rel(filepath.Clean(folder), filepath.Clean(dir))
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func prefixed(globs []string, prefix string) []model.Pattern {
	patterns := model.Patterns(globs)
	for i := range patterns {
		patterns[i].Prefix = prefix
	}
	return patterns
}
