package settings

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
)

// Folder is one watched folder and the settings global.toml gives it. Path
// has ~ expanded and is cleaned if it is absolute; a relative path stays as
// written, so the crawl can report it. Empty Key and Model mean the folder
// doesn't set them.
type Folder struct {
	Path    string
	Key     string
	Model   string
	Include []string
	Exclude []string
}

// folderFile is the settings an entry in a watch table can hold.
type folderFile struct {
	Key     string   `toml:"key"`
	Model   string   `toml:"model"`
	Include []string `toml:"include"`
	Exclude []string `toml:"exclude"`
}

// folderKeys are the keys an entry in a watch table defines.
var folderKeys = map[string]bool{"key": true, "model": true, "include": true, "exclude": true}

// knownKeys picks the names to suggest for an unknown key at path in
// global.toml: a key inside an entry of watch gets folderKeys, anything
// else globalKeys.
func knownKeys(path toml.Key) map[string]bool {
	if len(path) == 3 && path[0] == "watch" {
		return folderKeys
	}
	return globalKeys
}

// parseWatch reads the watch value raw as a list of folders or a table of
// folders. It returns the folders in list order, or sorted by path for a
// table, skipping empty ones. A list reads exactly as a table whose every
// value is empty. md must come from decoding data, the file that holds raw.
func parseWatch(file string, data []byte, md toml.MetaData, raw toml.Primitive) ([]Folder, error) {
	var entries []Folder
	var isTable bool
	switch md.Type("watch") {
	case "":
	case "Array":
		var paths []string
		if err := md.PrimitiveDecode(raw, &paths); err != nil {
			return nil, parseError(file, globalKeys, err)
		}
		for _, path := range paths {
			entries = append(entries, Folder{Path: path})
		}
	case "Hash":
		isTable = true
		if err := settingInWatch(file, data, md); err != nil {
			return nil, err
		}
		var table map[string]folderFile
		if err := md.PrimitiveDecode(raw, &table); err != nil {
			return nil, parseError(file, globalKeys, err)
		}
		for path, f := range table {
			entries = append(entries, Folder{Path: path, Key: f.Key, Model: f.Model, Include: f.Include, Exclude: f.Exclude})
		}
	default:
		return nil, fmt.Errorf("parse %s: watch takes a list of folders or a table of folders", file)
	}
	folders, err := cleanFolders(file, entries)
	if isTable {
		// A table comes out of a map in no set order.
		slices.SortFunc(folders, func(a, b Folder) int { return cmp.Compare(a.Path, b.Path) })
	}
	return folders, err
}

// settingInWatch returns an error if the watch table holds a table under
// the name of a setting, as when a person puts model = {} below a [watch]
// header meaning it for the top of the file. Without the error, it would
// read as a relative watched folder called model. The error gives the
// setting's name, which is one the daemon defines, and never other text
// from the file.
func settingInWatch(file string, data []byte, md toml.MetaData) error {
	for _, name := range slices.Sorted(maps.Keys(globalKeys)) {
		if md.Type("watch", name) != "Hash" {
			continue
		}
		msg := name + " is a setting, not a folder; move it above watch"
		if line := tableLine(data, name, keyLine(data, "watch")); line > 0 {
			msg = fmt.Sprintf("line %d: %s", line, msg)
		}
		return fmt.Errorf("parse %s: %s", file, msg)
	}
	return nil
}

// cleanFolders expands and cleans each folder's path, drops the empty ones,
// and rejects two that are the same folder.
func cleanFolders(file string, entries []Folder) ([]Folder, error) {
	var folders []Folder
	seen := make(map[string]bool)
	for _, f := range entries {
		path, err := expandHome(f.Path)
		if err != nil {
			return nil, err
		}
		if path == "" {
			continue
		}
		if filepath.IsAbs(path) {
			path = filepath.Clean(path)
		}
		if seen[path] {
			return nil, fmt.Errorf("parse %s: watch lists the folder %s more than once", file, path)
		}
		seen[path] = true
		f.Path = path
		folders = append(folders, f)
	}
	return folders, nil
}
