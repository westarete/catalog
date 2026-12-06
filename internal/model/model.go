// Package model holds the types the catalog daemon's components share.
package model

import "time"

// Hash is a lowercase hex SHA-256 digest of a file's contents.
type Hash string

// Recipe is the text of a document's recipe.
type Recipe string

// FileState records what the daemon last saw of one file.
type FileState struct {
	// Rel is the path relative to the catalog's folder, with "/" separators.
	Rel       string
	Size      int64
	ModTime   time.Time
	Hash      Hash
	ChangedAt time.Time
}

// Catalog is one folder tree that holds a .catalog/ folder.
type Catalog struct {
	// Dir is the absolute folder that holds .catalog/.
	Dir     string
	Include []string
	Exclude []string
}

// Pattern is a glob that matches a file by its path from the folder the
// pattern belongs to, which may be above the catalog.
type Pattern struct {
	// Glob is matched against the file's path from the folder the pattern
	// belongs to.
	Glob string
	// Prefix is the slash path from that folder to the catalog's folder, or ""
	// when they are the same folder.
	Prefix string
}

// Patterns returns each glob as a Pattern that matches from the catalog's own
// folder.
func Patterns(globs []string) []Pattern {
	patterns := make([]Pattern, len(globs))
	for i, glob := range globs {
		patterns[i] = Pattern{Glob: glob}
	}
	return patterns
}
