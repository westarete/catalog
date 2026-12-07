package daemon

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"westarete.com/catalog/internal/control"
	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/model"
)

// noKeyLoaded is why the daemon isn't summarizing the catalogs in a watched
// folder whose key keys.toml doesn't have.
const noKeyLoaded = "no API key loaded from keys.toml"

// noSettingsLoaded is why the daemon isn't summarizing anything before any
// global.toml has loaded.
const noSettingsLoaded = "no settings loaded from global.toml"

// Snapshot returns the status Run or Once published last, or a zero Snapshot
// before either starts. Any goroutine may call it.
func (d *Daemon) Snapshot() control.Snapshot {
	if s := d.snapshot.Load(); s != nil {
		return *s
	}
	return control.Snapshot{}
}

// publishStatus builds a new snapshot for Snapshot to return. The snapshot
// shares nothing with the loop's own state, so the loop never changes it
// after this. If the Store fails, the last snapshot stays.
func (d *Daemon) publishStatus() error {
	s, err := d.status()
	if err != nil {
		return err
	}
	d.snapshot.Store(&s)
	return nil
}

func (d *Daemon) status() (control.Snapshot, error) {
	s := control.Snapshot{
		Version:      d.Version,
		Started:      d.started,
		LastCrawl:    d.lastCrawl,
		ConfigErrors: d.configErrorLines(),
		Pauses:       d.pauses(),
		Failing:      d.reportedFailures(),
	}
	for _, dir := range d.crawled {
		c, failing, err := d.catalogStatus(dir)
		if err != nil {
			return s, err
		}
		s.Catalogs = append(s.Catalogs, c)
		s.Failing = append(s.Failing, failing...)
	}
	slices.SortFunc(s.Catalogs, func(a, b control.CatalogStatus) int {
		return strings.Compare(a.Dir, b.Dir)
	})
	slices.SortFunc(s.Failing, func(a, b control.FailingFile) int {
		return cmp.Or(strings.Compare(a.Dir, b.Dir), strings.Compare(a.Rel, b.Rel))
	})
	return s, nil
}

// pauses returns a Pause for each watched folder that owns a crawled
// catalog the daemon isn't summarizing, because no key is loaded for it or
// its client is paused, sorted by folder. A watched folder's catalogs share
// its key and model, so each folder gets at most one. If the crawl found no
// catalog and no key is loaded at all, there's no catalog to give a reason
// for, so each watched folder gets the missing key's. Before any
// global.toml has loaded, there are no watched folders to name, so pauses
// returns one Pause with no folder that says so.
func (d *Daemon) pauses() []control.Pause {
	// Before the first crawl, global.toml hasn't been read, so a missing key
	// says nothing yet.
	if d.lastCrawl.IsZero() {
		return nil
	}
	if d.GlobalPath != "" && d.loaded == nil {
		return []control.Pause{{Reason: noSettingsLoaded}}
	}
	if len(d.crawled) == 0 {
		return d.noKeyAnywhere()
	}
	byFolder := map[string]control.Pause{}
	for _, dir := range d.crawled {
		r := d.settingsFor(dir)
		if d.keys[r.KeyName] == "" {
			byFolder[r.Owner] = control.Pause{Folder: r.Owner, Reason: noKeyLoaded}
		} else if c := d.clients[clientKeyOf(r)]; c != nil && c.paused() {
			byFolder[r.Owner] = control.Pause{Folder: r.Owner, Until: c.pausedUntil, Reason: c.pauseReason}
		}
	}
	return slices.SortedFunc(maps.Values(byFolder), compareFolders)
}

// compareFolders orders pauses by their watched folder.
func compareFolders(a, b control.Pause) int {
	return strings.Compare(a.Folder, b.Folder)
}

// noKeyAnywhere returns a Pause for each watched folder if no key is loaded
// at all, and none otherwise.
func (d *Daemon) noKeyAnywhere() []control.Pause {
	if len(d.keys) != 0 {
		return nil
	}
	var ps []control.Pause
	for _, f := range d.Global.Watch {
		if filepath.IsAbs(f.Path) {
			ps = append(ps, control.Pause{Folder: f.Path, Reason: noKeyLoaded})
		}
	}
	slices.SortFunc(ps, compareFolders)
	return ps
}

// catalogStatus counts the files the last crawl recorded for the catalog in
// dir and returns the ones with a failure on record. The Store keeps a
// failure after its file is gone, so only current files are checked.
func (d *Daemon) catalogStatus(dir string) (control.CatalogStatus, []control.FailingFile, error) {
	files, err := d.Store.Files(dir)
	if err != nil {
		return control.CatalogStatus{}, nil, err
	}
	c := control.CatalogStatus{Dir: dir, Files: len(files)}
	var failing []control.FailingFile
	for rel, f := range files {
		summarized, toUpdate, err := d.summaryState(dir, f.Hash)
		if err != nil {
			return c, nil, err
		}
		if summarized {
			c.Summarized++
		}
		if toUpdate {
			c.ToUpdate++
		}
		fail, found, err := d.Store.Failure(dir, rel)
		if err != nil {
			return c, nil, err
		}
		if found {
			failing = append(failing, control.FailingFile{Dir: dir, Rel: rel, Error: fail.LastError, RetryAt: fail.RetryAt})
		}
	}
	c.Waiting = c.Files - c.Summarized
	return c, failing, nil
}

// summaryState reports whether content h in the catalog in dir has a
// summary for catalog.md to show, and whether the daemon will update it: it
// does when the summary is partial or under an older recipe. Only a file
// without a current summary costs a second Store query.
func (d *Daemon) summaryState(dir string, h model.Hash) (summarized, toUpdate bool, err error) {
	_, current, err := d.Store.Summary(h, d.recipeFor(dir))
	if err != nil || current {
		return current, false, err
	}
	_, _, older, err := d.Store.AnySummary(h)
	return older, older, err
}

// configErrorLines describes each config file that failed to load, in order.
func (d *Daemon) configErrorLines() []string {
	var lines []string
	for path, msg := range d.ConfigErrors() {
		lines = append(lines, path+": "+msg)
	}
	slices.Sort(lines)
	return lines
}

// reportedFailures lists the problems the daemon is reporting other than
// config errors: files and folders it can't read, and catalogs it can't
// publish. It tries each again on the next crawl.
func (d *Daemon) reportedFailures() []control.FailingFile {
	var out []control.FailingFile
	for k, p := range d.reported {
		if k.kind != journal.KindConfigError {
			out = append(out, control.FailingFile{Dir: k.dir, Rel: k.rel, Error: p.msg})
		}
	}
	return out
}
