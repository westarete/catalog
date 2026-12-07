package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"westarete.com/catalog/internal/settings"
)

// OnDisk returns the folder at path as the file system spells it: with
// every symbolic link resolved, and each part of the path named as its
// parent folder lists it. Two spellings of one folder, such as ~/Clients/acme
// and ~/Clients/Acme on a file system that ignores case, or a link and the
// folder it points to, then compare equal as strings, which is how
// settings matches catalogs with watched folders. A relative path, or one
// whose links can't be resolved, such as a folder that doesn't exist yet,
// comes back as written. If a folder above path can't be listed, path comes
// back with its links resolved and each part as written.
func OnDisk(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	listed, err := listedPath(resolved)
	if err != nil {
		return resolved
	}
	return listed
}

// listedPath returns path, a clean absolute path with no symbolic links in
// it, with each part named as its parent folder lists it.
func listedPath(path string) (string, error) {
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	listedParent, err := listedPath(parent)
	if err != nil {
		return "", err
	}
	name, err := listedName(listedParent, filepath.Base(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(listedParent, name), nil
}

// listedName returns the name under which the folder parent lists the file
// that name opens in it. The file system may find a file by a name its
// folder doesn't list, as when it ignores case or Unicode normalization, so
// listedName compares files, not names. It uses Lstat, so that a symbolic
// link in parent, which is a file of its own, never stands in for the file
// it points to.
func listedName(parent, name string) (string, error) {
	want, err := os.Lstat(filepath.Join(parent, name))
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
		return name, nil
	}
	for _, e := range entries {
		info, err := os.Lstat(filepath.Join(parent, e.Name()))
		if err == nil && os.SameFile(info, want) {
			return e.Name(), nil
		}
	}
	return "", fmt.Errorf("%s doesn't list %s", parent, name)
}

// WatchOnDisk returns g with each watched folder's path as OnDisk spells
// it. It returns an error if two watched folders are one folder on disk,
// as settings does for two that are one folder as written.
func WatchOnDisk(g settings.Global) (settings.Global, error) {
	onDisk, twice := firstOnDisk(g)
	if twice != "" {
		return settings.Global{}, duplicateError(twice)
	}
	return onDisk, nil
}

// duplicateError says that watch in global.toml lists folder more than
// once.
func duplicateError(folder string) error {
	return fmt.Errorf("parse %s: watch lists the folder %s more than once", settings.GlobalFile, folder)
}

// firstOnDisk returns g with each watched folder's path as OnDisk spells
// it, keeping only the first entry for each folder on disk, and the first
// folder it found more than once, or "" if it found none.
func firstOnDisk(g settings.Global) (settings.Global, string) {
	var watch []settings.Folder
	var twice string
	seen := make(map[string]bool, len(g.Watch))
	for _, f := range g.Watch {
		f.Path = OnDisk(f.Path)
		if seen[f.Path] {
			if twice == "" {
				twice = f.Path
			}
			continue
		}
		seen[f.Path] = true
		watch = append(watch, f)
	}
	g.Watch = watch
	return g, twice
}
