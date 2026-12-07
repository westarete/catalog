// Package daemon ties the catalog components together. A crawl finds the
// catalogs in each watched folder, records their files, and publishes their
// listings; a work step summarizes the one file the planner puts first.
package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"westarete.com/catalog/internal/control"
	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/model"
	"westarete.com/catalog/internal/models"
	"westarete.com/catalog/internal/profiler"
	"westarete.com/catalog/internal/settings"
	"westarete.com/catalog/internal/store"
)

// Daemon keeps the catalogs in the watched folders current. Only one
// goroutine may use a Daemon at a time, except that any goroutine may call
// Snapshot.
type Daemon struct {
	// Global holds the settings from global.toml, with each watched folder
	// spelled as WatchOnDisk spells it, so that catalogs match the watched
	// folders that contain them. Crawl replaces it if GlobalPath is set.
	Global      settings.Global
	Store       *store.Store
	JournalPath string
	// Roots, if set, lists the absolute folders Crawl crawls, and no others,
	// each spelled as OnDisk spells it. Each catalog still takes its
	// settings from the folders in Global.Watch.
	Roots []string
	// FS opens a folder for reading, given its absolute path.
	FS func(dir string) fs.FS
	// GlobalPath, if set, names the global.toml that each crawl rereads
	// first, so edits take effect without a restart.
	GlobalPath string
	// KeysPath names the keys.toml that each crawl rereads the API keys
	// from, after global.toml. It must be set if GlobalPath is.
	KeysPath string
	// NewProvider builds the Provider for a pair of API key and model the
	// first time a catalog needs it, and again when the key changes. It must
	// be set whenever a key may be loaded: from KeysPath, or by UseKeys.
	NewProvider func(apiKey, model string) models.Provider
	// Log receives the errors Run can't journal or act on, such as a failed
	// Store. If it's nil, Run drops them.
	Log *log.Logger
	// Version is the program's build version, which status reports.
	Version string

	// loaded holds the settings from the last global.toml that loaded, with
	// each watched folder as written, or nil if none has loaded since the
	// daemon started. While global.toml fails, each crawl spells these on
	// disk again to get Global.
	loaded *settings.Global

	// keys holds the API keys from keys.toml whose names the watched folders
	// in the last global.toml that loaded use, and no others. While
	// global.toml fails, that includes a key whose only entry is now a
	// duplicate on disk. They stay in memory only: no journal entry, error,
	// or status line holds a key or its name.
	keys settings.Keys
	// clients holds a client for each pair of key name and model that a
	// catalog has needed since its key last changed.
	clients map[clientKey]*client

	// crawled lists the catalogs the last crawl recorded, which are the
	// catalogs Work summarizes files in.
	crawled []string
	// catalogs holds the settings the last crawl worked out for each catalog
	// in crawled.
	catalogs map[string]settings.Resolved
	// lastGood holds each catalog's own settings from the last config.toml
	// that parsed. The settings are worked out again from it with the
	// current global.toml.
	lastGood map[string]settings.Catalog
	// changed holds the files that changed after the last crawl recorded
	// them; Work leaves them for the next crawl.
	changed map[fileKey]bool
	// reported holds the problems found since the last crawl began, and
	// carried the ones from the crawl before, while a crawl runs. A problem
	// that persists from one crawl to the next is journaled only once.
	reported, carried map[problemKey]problem

	// started is when Run started, and lastCrawl when the last crawl began.
	started, lastCrawl time.Time
	// snapshot is the status Run published last, for Snapshot.
	snapshot atomic.Pointer[control.Snapshot]
}

type fileKey struct{ dir, rel string }

// clientKey identifies a client by the name of its key in keys.toml and its
// model.
type clientKey struct{ keyName, model string }

// clientKeyOf returns the key name and model that settings r choose.
func clientKeyOf(r settings.Resolved) clientKey {
	return clientKey{r.KeyName, r.Model}
}

// client summarizes files for the catalogs whose settings choose its key and
// model. Each client pauses on its own, so a problem with one key's account
// stops only the catalogs that use it.
type client struct {
	key      clientKey
	provider models.Provider
	// apiKey is the key provider was built with, so UseKeys can tell when
	// keys.toml changes it.
	apiKey string

	// rejected holds the different files the model has rejected since it
	// last wrote a summary for this client; see suspectService.
	rejected map[fileKey]bool

	// failures counts the service problems in a row; Run doesn't summarize
	// with the client until pausedUntil. pauseReason is the latest
	// problem's error. Both are zero when the client isn't paused.
	failures    int
	pausedUntil time.Time
	pauseReason string
}

// paused reports whether Run must not summarize with c yet. Run ends a
// pause at the first step after it has passed (see readyToSummarize).
func (c *client) paused() bool {
	return !c.pausedUntil.IsZero()
}

// problemKey identifies a problem by its kind and its file or folder. part
// is "" for the problem itself, or names a second problem with the same
// file that is journaled on its own, such as the duplicate folder that
// globalFailed adds to another error in global.toml.
type problemKey struct{ kind, dir, rel, part string }

// problem is the latest error text for a problem, and whether it has been
// journaled.
type problem struct {
	msg       string
	journaled bool
}

// Once crawls, then summarizes every file waiting in the crawled catalogs,
// without waiting for files to stay unchanged. It stops at the first service
// problem and returns it. Either way, it then publishes a Snapshot of what it
// found.
func (d *Daemon) Once(ctx context.Context, clock func() time.Time) (err error) {
	d.started = clock()
	defer func() { err = errors.Join(err, d.publishStatus()) }()
	if err := d.Crawl(clock()); err != nil {
		return err
	}
	if err := d.checkKeys(); err != nil {
		return err
	}
	for {
		did, err := d.Work(ctx, clock(), true)
		if err != nil || !did {
			return err
		}
	}
}

// checkKeys returns noKeyError for the first crawled catalog, in sorted
// order, whose key keys.toml lacks, and nil if every crawled catalog has one.
// It builds no client.
func (d *Daemon) checkKeys() error {
	for _, dir := range slices.Sorted(slices.Values(d.crawled)) {
		if name := d.settingsFor(dir).KeyName; d.keys[name] == "" {
			return noKeyError(d.Global, name)
		}
	}
	return nil
}

// ConfigErrors returns the config files that failed to load on the last
// crawl, with the error for each. A catalog's config is named by the catalog's
// folder, and global.toml by its path. A part's error follows its file's,
// after "; "; a file has at most one part, and only with an error of its
// own.
func (d *Daemon) ConfigErrors() map[string]string {
	errs := map[string]string{}
	for k, p := range d.reported {
		if k.kind == journal.KindConfigError && k.part == "" {
			errs[filepath.Join(k.dir, k.rel)] = p.msg
		}
	}
	for k, p := range d.reported {
		if k.kind == journal.KindConfigError && k.part != "" {
			errs[filepath.Join(k.dir, k.rel)] += "; " + p.msg
		}
	}
	return errs
}

// settingsFor returns the settings the last crawl recorded for the catalog in
// dir. A catalog the crawl didn't record gets the settings it would have with
// no config.toml, so the model is never empty.
func (d *Daemon) settingsFor(dir string) settings.Resolved {
	if r, ok := d.catalogs[dir]; ok {
		return r
	}
	return settings.Resolve(d.Global, dir, settings.Catalog{})
}

// recipeFor returns the recipe for summaries of the catalog in dir, which
// follows the model its settings choose.
func (d *Daemon) recipeFor(dir string) model.Recipe {
	return profiler.Recipe(d.settingsFor(dir).Model)
}

// clientFor returns the client for the key and model that the settings of
// the catalog in dir choose, building it with NewProvider the first time.
// It returns nil if no key by that name is loaded.
func (d *Daemon) clientFor(dir string) *client {
	r := d.settingsFor(dir)
	apiKey := d.keys[r.KeyName]
	if apiKey == "" {
		return nil
	}
	k := clientKeyOf(r)
	if c := d.clients[k]; c != nil {
		return c
	}
	if d.clients == nil {
		d.clients = map[clientKey]*client{}
	}
	c := &client{key: k, provider: d.NewProvider(apiKey, r.Model), apiKey: apiKey}
	d.clients[k] = c
	return c
}

// foldersServedBy returns the sorted, distinct watched folders that own the
// crawled catalogs whose settings choose the key and model in k.
func (d *Daemon) foldersServedBy(k clientKey) []string {
	var folders []string
	for _, dir := range d.crawled {
		if r := d.settingsFor(dir); clientKeyOf(r) == k {
			folders = append(folders, r.Owner)
		}
	}
	slices.Sort(folders)
	return slices.Compact(folders)
}

// report journals a problem unless the same kind of problem with the same
// file or folder was already journaled since the crawl before this one. It
// compares no error text, since some errors name a new temporary file each
// time; it keeps the latest text for status. If the journal can't be
// written, the next report of the problem tries again.
func (d *Daemon) report(e journal.Event) error {
	return d.reportPart(e, "")
}

// reportPart reports e as the part of its file's problem that part names,
// journaling it on the same terms as report.
func (d *Daemon) reportPart(e journal.Event, part string) error {
	k := problemKey{e.Kind, e.Dir, e.Rel, part}
	p := problem{msg: e.Error, journaled: d.reported[k].journaled || d.carried[k].journaled}
	var err error
	if !p.journaled {
		err = journal.Append(d.JournalPath, e)
		p.journaled = err == nil
	}
	d.reported[k] = p
	return err
}

// resolve forgets a problem, so it is journaled again if it comes back.
func (d *Daemon) resolve(kind, dir, rel string) {
	delete(d.reported, problemKey{kind, dir, rel, ""})
}

// startCrawl moves the problems reported so far aside, so the crawl reports
// afresh and journals only the problems that are new or have changed.
func (d *Daemon) startCrawl() {
	d.carried, d.reported = d.reported, map[problemKey]problem{}
	d.crawled = nil
	d.catalogs = map[string]settings.Resolved{}
	d.changed = map[fileKey]bool{}
	if d.lastGood == nil {
		d.lastGood = map[string]settings.Catalog{}
	}
}

func (d *Daemon) endCrawl() {
	d.carried = nil
}
