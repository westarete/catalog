package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/settings"
)

// reloadGlobal rereads global.toml from GlobalPath, if it's set, spells
// each watched folder as it is on disk (see WatchOnDisk), and then reads
// the keys the watched folders use from keys.toml at KeysPath. If either
// file can't be read or doesn't parse, it journals the error and keeps what
// it loaded from that file last; while global.toml fails, it doesn't load
// keys.toml, but still checks its mode. If either file is world-accessible,
// it drops every key, so the daemon summarizes nothing until the owner
// fixes the file's mode. If keys.toml has no key by a name in use, the
// catalogs that need it get no client, and reloadGlobal journals one error
// for keys.toml that names the watched folders whose entries use each
// missing key.
func (d *Daemon) reloadGlobal(now time.Time) error {
	if d.GlobalPath == "" {
		return nil
	}
	g, err := readSettingsFile(d.GlobalPath, settings.ReadGlobalFile)
	var onDisk settings.Global
	if err == nil {
		onDisk, err = WatchOnDisk(g)
	}
	if err != nil {
		return d.globalFailed(now, err)
	}
	d.loaded = &g
	d.Global = onDisk
	keys, err := d.reloadKeys()
	d.UseKeys(keys)
	if err == nil {
		err = d.missingKeys()
	}
	if err != nil {
		return d.reportConfig(now, d.KeysPath, err)
	}
	return nil
}

// globalFailed journals err, the error from reading global.toml, and goes
// on with the settings loaded last, spelled on disk again (see
// lastGoodOnDisk). If two of their entries are now one folder on disk, it
// also reports that, unless err already says so, since the second entry's
// settings no longer apply: as a problem of its own, so the journal records
// it the first time it appears even if err was journaled before.
// globalFailed keeps the keys it loaded last, since it doesn't reread
// keys.toml, but drops every key if global.toml or keys.toml is
// world-accessible.
func (d *Daemon) globalFailed(now time.Time, err error) error {
	g, twice := d.lastGoodOnDisk()
	d.Global = g
	errs := []error{d.reportConfig(now, d.GlobalPath, err)}
	if dup := duplicateError(twice); twice != "" && err.Error() != dup.Error() {
		errs = append(errs, d.reportConfigPart(now, d.GlobalPath, duplicatePart, dup))
	}
	keysErr := keysWorldAccessible(d.KeysPath)
	if keysErr != nil {
		errs = append(errs, d.reportConfig(now, d.KeysPath, keysErr))
	}
	if errors.Is(err, settings.ErrWorldAccessible) || keysErr != nil {
		d.UseKeys(nil)
	} else {
		d.dropStaleClients()
	}
	return errors.Join(errs...)
}

// duplicatePart names the part of global.toml's config error that says two
// entries in the settings that loaded last are now one folder on disk.
const duplicatePart = "duplicate"

// lastGoodOnDisk returns the settings from the last global.toml that
// loaded, or Global before any has, with each watched folder spelled as it
// is on disk now. A folder can change on disk after the settings load, as
// when a folder that didn't exist becomes a link to another watched folder,
// so two entries may now be one folder: lastGoodOnDisk keeps the first, so
// the crawl visits the folder once, with one entry's settings, and returns
// that folder as twice. twice is "" if no two entries are one folder.
func (d *Daemon) lastGoodOnDisk() (g settings.Global, twice string) {
	last := d.Global
	if d.loaded != nil {
		last = *d.loaded
	}
	return firstOnDisk(last)
}

// keysWorldAccessible returns settings.ErrWorldAccessible, with the mode, if
// the keys.toml at path is world-accessible, and nil otherwise. It reads the
// file through settings, which checks the mode of the file it opened.
func keysWorldAccessible(path string) error {
	_, err := settings.ReadKeysFile(path)
	if errors.Is(err, settings.ErrWorldAccessible) {
		return err
	}
	return nil
}

// reloadKeys returns the keys in keys.toml at KeysPath. If the file is
// world-accessible, it returns none. If the file can't be read or doesn't
// parse, it returns the keys loaded last. Either way, it returns the error.
func (d *Daemon) reloadKeys() (settings.Keys, error) {
	keys, err := readSettingsFile(d.KeysPath, settings.ReadKeysFile)
	if errors.Is(err, settings.ErrWorldAccessible) {
		return nil, err
	}
	if err != nil {
		return d.keys, err
	}
	return keys, nil
}

// UseKeys keeps the keys in keys whose names the watched folders in Global
// use, and forgets the rest. Call it after Global is set from settings that
// loaded, or with nil to drop every key. It drops each client whose key it
// no longer keeps or whose key has changed, and each client for a pair of
// key name and model that no watched folder uses any more, so the next
// catalog that needs one builds it afresh. A dropped
// client's pause goes with it, so a fixed key doesn't wait out a backoff of
// up to 6 hours, and a folder moved to another key doesn't wait out the old
// key's. The new client starts unpaused, so its first success journals no
// resume.
func (d *Daemon) UseKeys(keys settings.Keys) {
	d.keys = settings.Keys{}
	for _, name := range settings.KeysInUse(d.Global) {
		if keys[name] != "" {
			d.keys[name] = keys[name]
		}
	}
	d.dropStaleClients()
}

// dropStaleClients drops each client whose key the daemon no longer keeps
// or whose key has changed, and each client for a pair of key name and
// model that no watched folder in Global uses any more.
func (d *Daemon) dropStaleClients() {
	inUse := pairsInUse(d.Global)
	for k, c := range d.clients {
		if d.keys[k.keyName] != c.apiKey || !inUse[k] {
			delete(d.clients, k)
		}
	}
}

// pairsInUse returns the pairs of key name and model that the watched
// folders in g choose. A catalog takes its key and model from the
// innermost watched folder that contains it, so these are the pairs every
// crawled catalog uses.
func pairsInUse(g settings.Global) map[clientKey]bool {
	pairs := map[clientKey]bool{}
	for _, f := range g.Watch {
		if filepath.IsAbs(f.Path) {
			pairs[clientKeyOf(settings.Resolve(g, f.Path, settings.Catalog{}))] = true
		}
	}
	return pairs
}

// missingKeys returns one error for every key in use that keys.toml
// doesn't have, or nil if it has them all.
func (d *Daemon) missingKeys() error {
	var msgs []string
	for _, name := range settings.KeysInUse(d.Global) {
		if d.keys[name] == "" {
			msgs = append(msgs, noKeyError(d.Global, name).Error())
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	// Sorted by text, not by name, so the order says nothing about names.
	slices.Sort(msgs)
	return errors.New(strings.Join(msgs, "; "))
}

// noKeyError says that keys.toml has no key called name, and where the name
// comes from: the watched folders whose entries set name as their key, and
// global.toml if a folder takes name from its top level. It never includes
// name, since a person may have pasted the key itself there.
func noKeyError(g settings.Global, name string) error {
	folders, topLevel := settings.FoldersAsking(g, name)
	var askers string
	switch len(folders) {
	case 0:
		return errors.New("no key under the name global.toml asks for")
	case 1:
		askers = "the watched folder " + folders[0]
	default:
		askers = "the watched folders " + strings.Join(folders, ", ")
	}
	if topLevel {
		return fmt.Errorf("no key under the name global.toml and %s ask for", askers)
	}
	verb := "ask"
	if len(folders) == 1 {
		verb = "asks"
	}
	return fmt.Errorf("no key under the name %s %s for", askers, verb)
}

// reportConfig journals err as a config error in the settings file at path.
func (d *Daemon) reportConfig(now time.Time, path string, err error) error {
	return d.reportConfigPart(now, path, "", err)
}

// reportConfigPart journals err as the part of the config error in the
// settings file at path that part names (see reportPart).
func (d *Daemon) reportConfigPart(now time.Time, path, part string, err error) error {
	return d.reportPart(journal.Event{
		Time: now, Kind: journal.KindConfigError,
		Dir: filepath.Dir(path), Rel: filepath.Base(path),
		Error: err.Error(),
	}, part)
}

// readSettingsFile reads the settings file at path with read, and says how
// to fix a missing one.
func readSettingsFile[T any](path string, read func(string) (T, error)) (T, error) {
	v, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return v, errors.New("not found; run catalog setup")
	}
	return v, err
}
