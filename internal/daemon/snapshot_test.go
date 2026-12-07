package daemon

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"westarete.com/catalog/internal/control"
	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/models"
	"westarete.com/catalog/internal/settings"
)

func failingPaths(s control.Snapshot) []string {
	var out []string
	for _, f := range s.Failing {
		out = append(out, filepath.Join(f.Dir, f.Rel))
	}
	return out
}

func TestDaemonSnapshot(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(400)
	step(t, d, start)

	at := start.Add(quiet)
	step(t, d, at)

	s := d.Snapshot()
	if len(s.Failing) != 1 {
		t.Fatalf("failing = %+v, want a.md", s.Failing)
	}
	f := s.Failing[0]
	want, _, err := d.Store.Failure(root, "a.md")
	if err != nil {
		t.Fatal(err)
	}
	if f.Dir != root || f.Rel != "a.md" || f.Error != want.LastError || f.Error == "" || !f.RetryAt.Equal(at.Add(time.Minute)) {
		t.Errorf("failing file = %+v, want a.md, %q, retry at %v", f, want.LastError, at.Add(time.Minute))
	}
}

func TestSnapshotCarriesVersion(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	d, _ := newDaemon(t, root)
	d.Version = "0.7.3"
	step(t, d, start)

	if got := d.Snapshot().Version; got != "0.7.3" {
		t.Errorf("Snapshot().Version = %q, want 0.7.3", got)
	}
}

func TestSnapshotCountsEachCatalog(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, filepath.Join(root, "one"))
	makeCatalog(t, filepath.Join(root, "two"))
	writeFile(t, root, "one/a.md", body("a"))
	writeFile(t, root, "one/b.md", body("b"))
	writeFile(t, root, "one/c.md", body("c"))
	writeFile(t, root, "two/d.md", body("d"))
	d, p := newDaemon(t, root)
	p.fail["b"] = apiError(400)
	step(t, d, start)
	writeFile(t, root, "one/c.md", body("c2"))

	at := start.Add(quiet)
	step(t, d, at)

	s := d.Snapshot()
	want := []control.CatalogStatus{
		// a's summary is partial, so it's summarized and has an update to
		// come once c has a summary. b failed and c changed, so both wait.
		{Dir: filepath.Join(root, "one"), Files: 3, Summarized: 1, Waiting: 2, ToUpdate: 1},
		{Dir: filepath.Join(root, "two"), Files: 1, Summarized: 1, Waiting: 0},
	}
	if fmt.Sprint(s.Catalogs) != fmt.Sprint(want) {
		t.Errorf("catalogs = %+v\nwant %+v", s.Catalogs, want)
	}
	if !s.Started.Equal(at) || !s.LastCrawl.Equal(at) {
		t.Errorf("started %v, last crawl %v; want both %v", s.Started, s.LastCrawl, at)
	}
}

// A summary under an older recipe still shows in the catalog, so the file
// counts as summarized, with an update to come under the current recipe.
func TestSnapshotCountsOlderRecipeAsToUpdate(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	once(t, d, start)
	d.Global.Model = "claude-other"
	p.fail["a"] = apiError(400)

	step(t, d, start.Add(time.Minute))

	c := d.Snapshot().Catalogs
	want := []control.CatalogStatus{{Dir: root, Files: 1, Summarized: 1, ToUpdate: 1}}
	if !slices.Equal(c, want) {
		t.Errorf("catalogs = %+v, want %+v", c, want)
	}
}

// Problems the crawl finds show in status while they last.
func TestSnapshotShowsCrawlProblems(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	makeCatalog(t, proj)
	writeFile(t, proj, "a.md", body("a"))
	writeFile(t, proj, "locked.md", body("locked"))
	writeFile(t, root, "private/x.md", body("x"))
	d, _ := newDaemon(t, root)
	chmod(t, filepath.Join(proj, "locked.md"), 0o000)
	chmod(t, filepath.Join(root, "private"), 0o000)
	chmod(t, filepath.Join(proj, ".catalog"), 0o555)

	step(t, d, start)

	s := d.Snapshot()
	want := []string{filepath.Join(root, "private"), proj, filepath.Join(proj, "locked.md")}
	if fmt.Sprint(failingPaths(s)) != fmt.Sprint(want) {
		t.Fatalf("failing = %+v, want %v", s.Failing, want)
	}
	for _, f := range s.Failing {
		if f.Error == "" || !f.RetryAt.IsZero() {
			t.Errorf("failing %+v, want an error and no retry time", f)
		}
	}
	if s.Failing[2].Error != unreadable {
		t.Errorf("locked.md error = %q, want %q", s.Failing[2].Error, unreadable)
	}

	for _, p := range []string{filepath.Join(proj, "locked.md"), filepath.Join(root, "private"), filepath.Join(proj, ".catalog")} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	step(t, d, start.Add(time.Minute))

	if s := d.Snapshot(); len(s.Failing) != 0 {
		t.Errorf("failing after the fix = %+v", s.Failing)
	}
}

// The Store keeps a file's failure after the file is gone, but status lists
// only the files a catalog still has.
func TestSnapshotForgetsDeletedFile(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(400)
	once(t, d, start)
	if err := os.Remove(filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}

	step(t, d, start.Add(time.Minute))

	if s := d.Snapshot(); len(s.Failing) != 0 {
		t.Errorf("failing = %+v, want none", s.Failing)
	}
}

func TestSnapshotShowsConfigErrors(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, ".catalog/config.toml", "include = [[[")
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	step(t, d, start)
	if err := os.WriteFile(d.GlobalPath, []byte("garbage = [[["), 0o600); err != nil {
		t.Fatal(err)
	}

	step(t, d, start.Add(time.Minute))

	errs := d.Snapshot().ConfigErrors
	want := []string{d.GlobalPath + ": parse global.toml", root + ": parse config.toml"}
	slices.Sort(want)
	if len(errs) != 2 || !strings.HasPrefix(errs[0], want[0]) || !strings.HasPrefix(errs[1], want[1]) {
		t.Errorf("config errors = %q, want lines starting %q in order", errs, want)
	}
}

func TestSnapshotShowsPause(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(529)
	step(t, d, start)
	at := start.Add(quiet)

	step(t, d, at)

	assertPausedUntil(t, d, root, at.Add(time.Minute), "529")

	delete(p.fail, "a")
	step(t, d, at.Add(time.Minute))

	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses after resuming = %+v, want none", s.Pauses)
	}
}

// Status has a pause for each watched folder the daemon isn't summarizing:
// one waiting out a service problem with its key, and one with no key.
func TestStatusPauseLinePerFolder(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), `one = "key-one"`)
	step(t, d, start)
	at := start.Add(quiet)

	step(t, d, at)

	ps := d.Snapshot().Pauses
	if len(ps) != 2 {
		t.Fatalf("pauses = %+v, want two", ps)
	}
	if ps[0].Folder != a || !ps[0].Until.Equal(at.Add(time.Minute)) || !strings.Contains(ps[0].Reason, "529") {
		t.Errorf("first pause = %+v, want %s until %v for the 529 error", ps[0], a, at.Add(time.Minute))
	}
	if want := (control.Pause{Folder: b, Reason: "no API key loaded from keys.toml"}); ps[1] != want {
		t.Errorf("second pause = %+v, want %+v", ps[1], want)
	}
}

// Once a pause has passed, status stops showing it, even if no file is ready
// to summarize. The next success still journals the resume.
func TestSnapshotClearsPauseWhenItEnds(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(529)
	step(t, d, start)
	at := start.Add(quiet)
	step(t, d, at)
	delete(p.fail, "a")
	if err := os.Remove(filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}

	step(t, d, at.Add(time.Minute))

	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses after the pause ended = %+v, want none", s.Pauses)
	}
	writeFile(t, root, "b.md", body("b"))
	step(t, d, at.Add(2*time.Minute))
	step(t, d, at.Add(2*time.Minute+quiet))
	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != "[pause resume]" {
		t.Errorf("journal = %v, want [pause resume]", got)
	}
}

// A new API key ends a pause, so status stops showing it before the daemon
// tries the new key.
func TestSnapshotClearsPauseOnNewKey(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	p.fail["a"] = apiError(401)
	step(t, d, start)
	step(t, d, start.Add(quiet))
	replaceKey(t, d)
	var seen []control.Snapshot
	d.NewProvider = func(string, string) models.Provider {
		return providerFunc(func(ctx context.Context, req models.Request) (models.Response, error) {
			seen = append(seen, d.Snapshot())
			return p.Complete(ctx, req)
		})
	}

	step(t, d, start.Add(quiet+10*time.Second))

	if len(seen) != 1 || len(seen[0].Pauses) != 0 {
		t.Errorf("snapshots while trying the new key = %+v, want one with no pause", seen)
	}
}

// With no API key, the daemon still lists files but summarizes none, and
// status says why.
func TestRunWithoutAPIKey(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	writeSettings(t, d.KeysPath, `other = "key-1"`)
	d.Global, d.keys, d.clients = noGlobal(), nil, nil

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if p.calls() != 0 {
		t.Errorf("calls without a key = %d, want 0", p.calls())
	}
	entry(t, catalogText(t, root), "a.md")
	s := d.Snapshot()
	if want := d.KeysPath + ": no key under the name global.toml asks for"; len(s.ConfigErrors) != 1 || s.ConfigErrors[0] != want {
		t.Errorf("config errors = %q, want %q", s.ConfigErrors, want)
	}
	if want := []control.Pause{{Folder: root, Reason: "no API key loaded from keys.toml"}}; !slices.Equal(s.Pauses, want) {
		t.Errorf("pauses = %+v, want %+v", s.Pauses, want)
	}

	writeGlobal(t, d, root, "")
	step(t, d, start.Add(quiet+time.Minute))

	if p.calls() != 1 {
		t.Errorf("calls after adding the key = %d, want 1", p.calls())
	}
	if s := d.Snapshot(); len(s.ConfigErrors) != 0 || len(s.Pauses) != 0 {
		t.Errorf("after adding the key: config errors %q, pauses %+v", s.ConfigErrors, s.Pauses)
	}
}

// Removing the key from keys.toml stops summarizing, though the daemon had a
// key before.
func TestRunStopsWhenKeyRemoved(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	step(t, d, start)
	writeSettings(t, d.KeysPath, "")

	step(t, d, start.Add(quiet))

	if p.calls() != 0 || len(d.clients) != 0 {
		t.Errorf("calls = %d, clients %v; want none", p.calls(), d.clients)
	}
}

// A daemon started with no global.toml keeps running, reports the missing
// file, says it isn't summarizing for want of settings, and starts work
// once the file appears. A global.toml that breaks later doesn't bring the
// line back, since the daemon goes on with the settings that loaded last.
func TestRunWithoutGlobal(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t)
	useGlobal(t, d, p, root, "")
	if err := os.Remove(d.GlobalPath); err != nil {
		t.Fatal(err)
	}
	d.Global, d.keys, d.clients = noGlobal(), nil, nil

	step(t, d, start)

	s := d.Snapshot()
	if len(s.ConfigErrors) != 1 || !strings.HasPrefix(s.ConfigErrors[0], d.GlobalPath+": ") {
		t.Errorf("config errors = %q, want global.toml's", s.ConfigErrors)
	}
	if len(s.Catalogs) != 0 {
		t.Errorf("catalogs %+v, want none", s.Catalogs)
	}
	if want := []control.Pause{{Reason: "no settings loaded from global.toml"}}; !slices.Equal(s.Pauses, want) {
		t.Errorf("pauses = %+v, want %+v", s.Pauses, want)
	}

	writeGlobal(t, d, root, "")
	step(t, d, start.Add(time.Minute))
	step(t, d, start.Add(time.Minute+quiet))

	if p.calls() != 1 {
		t.Errorf("calls once global.toml exists = %d, want 1", p.calls())
	}
	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses once global.toml exists = %+v, want none", s.Pauses)
	}

	writeSettings(t, d.GlobalPath, "model = [[[")
	step(t, d, start.Add(2*time.Minute))

	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses once global.toml breaks = %+v, want none", s.Pauses)
	}
}

// A daemon with no global path set takes its settings from Global, so it
// never says no settings loaded.
func TestRunWithoutGlobalPathHasSettings(t *testing.T) {
	d, _ := newDaemon(t)

	step(t, d, start)

	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses = %+v, want none", s.Pauses)
	}
}

// A catalog the last crawl didn't record takes the settings it would have
// with no config.toml, from the watched folders that contain it.
func TestSettingsForCatalogNotCrawled(t *testing.T) {
	d, _ := newDaemon(t)
	d.Global.Watch = []settings.Folder{{Path: "/s/acme", Key: "acme", Model: "m", Exclude: []string{"x/**"}}}
	dir := "/s/acme/site"

	got := d.settingsFor(dir)

	want := settings.Resolve(d.Global, dir, settings.Catalog{})
	if !reflect.DeepEqual(got, want) || got.KeyName != "acme" || got.Model != "m" || got.Owner != "/s/acme" {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
}

// A daemon with a key loaded doesn't blame a missing key before it finds a
// catalog.
func TestRunWithKeyAndNoCatalogYet(t *testing.T) {
	d, _ := newDaemon(t, t.TempDir())

	step(t, d, start)

	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses = %+v, want none", s.Pauses)
	}
}

// noGlobal is the daemon's settings before any global.toml has loaded.
func noGlobal() settings.Global { return settings.Global{} }

func TestSnapshotBeforeRun(t *testing.T) {
	d, _ := newDaemon(t)

	if s := d.Snapshot(); !s.Started.IsZero() || s.Catalogs != nil {
		t.Errorf("snapshot before Run = %+v, want zero", s)
	}
}

// Run publishes a snapshot as soon as it starts, before its first crawl ends.
// That snapshot doesn't blame a missing API key, since global.toml hasn't
// been read yet.
func TestRunPublishesStartAtOnce(t *testing.T) {
	root := t.TempDir()
	d, _ := newDaemon(t, root)
	d.keys = nil
	var seen control.Snapshot
	fsys := d.FS
	d.FS = func(dir string) fs.FS {
		seen = d.Snapshot()
		return fsys(dir)
	}

	step(t, d, start)

	if !seen.Started.Equal(start) || !seen.LastCrawl.IsZero() || len(seen.Pauses) != 0 {
		t.Errorf("snapshot during the first crawl = %+v, want started at %v, no crawl, and no pause", seen, start)
	}
	// The crawl found no catalog, so the pause names the watched folder.
	want := []control.Pause{{Folder: root, Reason: "no API key loaded from keys.toml"}}
	if s := d.Snapshot(); !slices.Equal(s.Pauses, want) {
		t.Errorf("pauses after the first crawl = %+v, want %+v", s.Pauses, want)
	}
}

// Another goroutine may read snapshots while Run works. Run this test with
// -race.
func TestSnapshotWhileRunning(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	for i := range 5 {
		writeFile(t, root, fmt.Sprintf("f%d.md", i), body(fmt.Sprintf("f%d", i)))
	}
	d, _ := newDaemon(t, root)
	step(t, d, start)
	tick := make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- d.Run(t.Context(), fixedClock(start.Add(quiet)), tick) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		s := d.Snapshot()
		if len(s.Catalogs) == 1 && s.Catalogs[0].Summarized == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot never showed all five summarized: %+v", s)
		}
		time.Sleep(time.Millisecond)
	}
	close(tick)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Once leaves its status in Snapshot, so `catalog daemon --once` can say
// what it found, even when it stops at a service problem.
func TestOncePublishesStatus(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(400)
	p.fail["b"] = apiError(529)

	if err := d.Once(context.Background(), fixedClock(start)); err == nil {
		t.Fatal("Once returned no error for the service problem")
	}

	s := d.Snapshot()
	if !s.Started.Equal(start) || !s.LastCrawl.Equal(start) {
		t.Errorf("started %v, last crawl %v; want both %v", s.Started, s.LastCrawl, start)
	}
	want := []control.CatalogStatus{{Dir: root, Files: 2, Waiting: 2}}
	if !slices.Equal(s.Catalogs, want) {
		t.Errorf("catalogs = %+v, want %+v", s.Catalogs, want)
	}
	if got := failingPaths(s); !slices.Equal(got, []string{filepath.Join(root, "a.md")}) {
		t.Errorf("failing = %v, want a.md", got)
	}
}

// A world-accessible global.toml stops summarizing,
// though the daemon had a key before, and a fixed mode starts it again.
func TestRunStopsWhileGlobalIsWorldAccessible(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, "")
	if err := os.Chmod(d.GlobalPath, 0o644); err != nil {
		t.Fatal(err)
	}

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if p.calls() != 0 {
		t.Errorf("calls while global.toml is open = %d, want 0", p.calls())
	}
	if len(d.keys) != 0 || len(d.clients) != 0 {
		t.Errorf("kept %d keys and %d clients while global.toml is open", len(d.keys), len(d.clients))
	}
	s := d.Snapshot()
	if len(s.ConfigErrors) != 1 || !strings.Contains(s.ConfigErrors[0], "world-accessible") {
		t.Errorf("config errors = %q, want one about world access", s.ConfigErrors)
	}

	if err := os.Chmod(d.GlobalPath, 0o600); err != nil {
		t.Fatal(err)
	}
	step(t, d, start.Add(quiet+time.Minute))

	if p.calls() != 1 {
		t.Errorf("calls after the fix = %d, want 1", p.calls())
	}
	if fmt.Sprint(*built) != "[key-1 claude-haiku-5-5]" {
		t.Errorf("built %v, want one provider after the fix", *built)
	}
	if s := d.Snapshot(); len(s.ConfigErrors) != 0 {
		t.Errorf("config errors after the fix = %q", s.ConfigErrors)
	}
}

// A world-accessible keys.toml stops summarizing, though the daemon had a
// key before, and a fixed mode starts it again.
func TestRunStopsWhileKeysIsWorldAccessible(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, "")
	if err := os.Chmod(d.KeysPath, 0o644); err != nil {
		t.Fatal(err)
	}

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if p.calls() != 0 || len(d.clients) != 0 {
		t.Errorf("calls while keys.toml is open = %d, clients %v; want none", p.calls(), d.clients)
	}
	if len(d.keys) != 0 {
		t.Errorf("kept %d keys while keys.toml is open", len(d.keys))
	}
	s := d.Snapshot()
	if len(s.ConfigErrors) != 1 || !strings.HasPrefix(s.ConfigErrors[0], d.KeysPath+": world-accessible") {
		t.Errorf("config errors = %q, want one about keys.toml's world access", s.ConfigErrors)
	}

	if err := os.Chmod(d.KeysPath, 0o600); err != nil {
		t.Fatal(err)
	}
	step(t, d, start.Add(quiet+time.Minute))

	if p.calls() != 1 {
		t.Errorf("calls after the fix = %d, want 1", p.calls())
	}
	if fmt.Sprint(*built) != "[key-1 claude-haiku-5-5]" {
		t.Errorf("built %v, want one provider after the fix", *built)
	}
	if s := d.Snapshot(); len(s.ConfigErrors) != 0 {
		t.Errorf("config errors after the fix = %q", s.ConfigErrors)
	}
}

// A keys.toml made world-accessible while global.toml fails still drops the
// key, though the daemon doesn't load keys.toml until global.toml loads.
func TestKeysWorldAccessibleWhileGlobalFails(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	writeSettings(t, d.GlobalPath, "watch = [[[ garbage")
	if err := os.Chmod(d.KeysPath, 0o644); err != nil {
		t.Fatal(err)
	}

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if p.calls() != 0 || len(d.clients) != 0 || len(d.keys) != 0 {
		t.Errorf("calls = %d, clients %v, keys %d; want none", p.calls(), d.clients, len(d.keys))
	}
	s := d.Snapshot()
	var keysErrs int
	for _, e := range s.ConfigErrors {
		if strings.HasPrefix(e, d.KeysPath+": world-accessible") {
			keysErrs++
		}
	}
	if len(s.ConfigErrors) != 2 || keysErrs != 1 {
		t.Errorf("config errors = %q, want one for global.toml and one about keys.toml's world access", s.ConfigErrors)
	}
}

// With no watched folder setting a model, a change to the top-level model
// marks every catalog's files to update.
func TestCatalogWithoutOwnFolderModelUsesTopLevel(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	makeCatalog(t, a)
	makeCatalog(t, b)
	writeFile(t, a, "x.md", body("x"))
	writeFile(t, b, "y.md", body("y"))
	d, _ := newDaemon(t, a, b)
	once(t, d, start)

	d.Global.Model = "claude-other"
	crawl(t, d, start.Add(time.Hour))
	if err := d.publishStatus(); err != nil {
		t.Fatal(err)
	}

	want := []control.CatalogStatus{
		{Dir: a, Files: 1, Summarized: 1, ToUpdate: 1},
		{Dir: b, Files: 1, Summarized: 1, ToUpdate: 1},
	}
	if got := d.Snapshot().Catalogs; !slices.Equal(got, want) {
		t.Errorf("catalogs = %+v, want %+v", got, want)
	}
}
