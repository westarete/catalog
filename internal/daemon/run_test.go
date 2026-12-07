package daemon

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"westarete.com/catalog/internal/control"
	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/models"
	"westarete.com/catalog/internal/profiler"
	"westarete.com/catalog/internal/settings"
)

// quiet is how long a file must stay unchanged before Run summarizes it.
const quiet = 3 * time.Minute

// step runs the loop for exactly one step at now: Run steps once at the
// start, and the closed tick channel then stops it.
func step(t *testing.T, d *Daemon, now time.Time) {
	t.Helper()
	runTicks(t, d, now)
}

// runTicks runs the loop with the given ticks already waiting, then stops it
// when they run out. The clock reads now throughout.
func runTicks(t *testing.T, d *Daemon, now time.Time, ticks ...time.Time) {
	t.Helper()
	tick := make(chan time.Time, len(ticks))
	for _, at := range ticks {
		tick <- at
	}
	close(tick)
	if err := d.Run(context.Background(), fixedClock(now), tick); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func kinds(t *testing.T, d *Daemon, want ...string) []string {
	t.Helper()
	keep := map[string]bool{}
	for _, k := range want {
		keep[k] = true
	}
	var got []string
	for _, e := range journalEvents(t, d) {
		if keep[e.Kind] {
			got = append(got, e.Kind)
		}
	}
	return got
}

// clientDropper fails like a service outage, after dropping every client
// the daemon holds, as a change to the settings between the request and the
// pause would.
type clientDropper struct{ d *Daemon }

func (p clientDropper) Complete(context.Context, models.Request) (models.Response, error) {
	p.d.clients = nil
	return models.Response{}, apiError(529)
}

// The pause goes to the client whose request failed, whatever the daemon's
// clients hold by then.
func TestPauseActsOnClientThatFailed(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, _ := newDaemon(t, root)
	setProvider(d, clientDropper{d})
	crawl(t, d, start)
	cl := d.clientFor(root)

	failedAt := start.Add(quiet)
	d.summarizeNext(context.Background(), failedAt, failedAt)

	if !cl.paused() || cl.failures != 1 {
		t.Errorf("client that failed: paused %v, failures %d; want paused after 1", cl.paused(), cl.failures)
	}
}

func TestRunPausesOnServiceProblem(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(529)

	step(t, d, start)
	if p.calls() != 0 {
		t.Fatalf("calls before the file settled = %d, want 0", p.calls())
	}
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	if p.calls() != 1 {
		t.Fatalf("calls = %d, want 1", p.calls())
	}
	assertPausedUntil(t, d, root, failedAt.Add(time.Minute), "529")

	writeFile(t, root, "b.md", body("b"))
	step(t, d, failedAt.Add(30*time.Second))
	delete(p.fail, "a")
	step(t, d, failedAt.Add(time.Minute-time.Second))
	if p.calls() != 1 {
		t.Errorf("calls while paused = %d, want 1", p.calls())
	}
	if got := entry(t, catalogText(t, root), "b.md"); !strings.Contains(got, "Not summarized yet.") {
		t.Errorf("no listing published while paused: b.md entry = %q", got)
	}

	step(t, d, failedAt.Add(time.Minute))
	if p.calls() != 2 {
		t.Errorf("calls after the pause = %d, want 2", p.calls())
	}
	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != "[pause resume]" {
		t.Errorf("journal = %v, want [pause resume]", got)
	}
	pauses := eventsOfKind(t, d, journal.KindPause)
	if !pauses[0].Time.Equal(failedAt) || !strings.Contains(pauses[0].Error, "529") {
		t.Errorf("pause event = %+v", pauses[0])
	}
	if !eventsOfKind(t, d, journal.KindResume)[0].Time.Equal(failedAt.Add(time.Minute)) {
		t.Errorf("resume event = %+v", eventsOfKind(t, d, journal.KindResume)[0])
	}
	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses after resuming = %+v, want none", s.Pauses)
	}
}

// assertPausedUntil checks that status shows exactly one pause: for the
// watched folder, until the time, for a reason holding cause.
func assertPausedUntil(t *testing.T, d *Daemon, folder string, until time.Time, cause string) {
	t.Helper()
	ps := d.Snapshot().Pauses
	if len(ps) != 1 || ps[0].Folder != folder || !ps[0].Until.Equal(until) || !strings.Contains(ps[0].Reason, cause) {
		t.Errorf("pauses = %+v, want one for %s until %v for %q", ps, folder, until, cause)
	}
}

// Each service problem in a row doubles the pause, but only the first one
// journals a pause. A success ends the run of problems, so the next pause is
// short again.
func TestRunBacksOffWhileServiceKeepsFailing(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(529)
	step(t, d, start)

	t0 := start.Add(quiet)
	step(t, d, t0)                      // fails: paused for 1 minute
	step(t, d, t0.Add(time.Minute))     // fails again: paused for 2 more
	step(t, d, t0.Add(3*time.Minute-1)) // still paused
	if p.calls() != 2 {
		t.Fatalf("calls = %d, want 2", p.calls())
	}
	assertPausedUntil(t, d, root, t0.Add(3*time.Minute), "529")
	delete(p.fail, "a")
	step(t, d, t0.Add(3*time.Minute))
	if p.calls() != 3 {
		t.Fatalf("calls after the longer pause = %d, want 3", p.calls())
	}

	t1 := t0.Add(3 * time.Minute)
	writeFile(t, root, "c.md", body("c"))
	p.fail["c"] = apiError(529)
	step(t, d, t1)
	step(t, d, t1.Add(quiet)) // fails: paused for 1 minute, not 4
	assertPausedUntil(t, d, root, t1.Add(quiet+time.Minute), "529")
	delete(p.fail, "c")
	step(t, d, t1.Add(quiet+time.Minute))
	if p.calls() != 5 {
		t.Errorf("calls = %d, want 5", p.calls())
	}
	want := "[pause resume pause resume]"
	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != want {
		t.Errorf("journal = %v, want %s", got, want)
	}
}

// A file the model rejects shows that the service answered, so it ends a
// pause as a summary would.
func TestRunResumesOnFileProblem(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	p.fail["a"] = apiError(529)
	step(t, d, start)
	step(t, d, start.Add(quiet))

	p.fail["a"] = apiError(400)
	step(t, d, start.Add(quiet+time.Minute))

	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != "[pause resume]" {
		t.Errorf("journal = %v, want [pause resume]", got)
	}
}

func TestRunSummarizesEveryWaitingFile(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	for _, name := range []string{"a", "b", "c"} {
		writeFile(t, root, name+".md", body(name))
	}
	d, p := newDaemon(t, root)
	step(t, d, start)

	step(t, d, start.Add(quiet))

	// a and b are summarized again once c has a summary.
	assertNames(t, requestedNames(p), "a", "b", "c", "a", "b")
	for _, name := range []string{"a", "b", "c"} {
		if got := entry(t, catalogText(t, root), name+".md"); !strings.Contains(got, summaryOf(name)) {
			t.Errorf("%s entry = %q", name, got)
		}
	}
	if n := len(eventsOfKind(t, d, journal.KindResume)); n != 0 {
		t.Errorf("resume events without a pause = %d", n)
	}
}

func TestRunPicksUpNewCatalog(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	writeFile(t, proj, "a.md", body("a"))
	d, _ := newDaemon(t, root)

	step(t, d, start)
	assertNoCatalog(t, proj)

	makeCatalog(t, proj)
	step(t, d, start.Add(time.Minute))
	entry(t, catalogText(t, proj), "a.md")
}

// Asking whether a step may summarize builds no client: a client costs a
// Provider, and only summarizing a file needs one.
func TestReadyToSummarizeBuildsNoClient(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	d, p := newDaemon(t, root)
	built := 0
	d.NewProvider = func(string, string) models.Provider {
		built++
		return p
	}
	crawl(t, d, start)

	ready := d.readyToSummarize(start)

	if !ready || built != 0 || len(d.clients) != 0 {
		t.Errorf("ready %v, providers built %d, clients %v; want ready and none built", ready, built, d.clients)
	}
}

// useGlobal makes the daemon reread its settings from a global.toml that
// watches root and adds extra, and its keys from a keys.toml beside it, and
// has NewProvider record each provider it builds and hand back p. The daemon
// starts with p already built for root's catalog under key-1, so built
// lists only the providers a change to the settings calls for.
func useGlobal(t *testing.T, d *Daemon, p *fakeProvider, root, extra string) *[]string {
	t.Helper()
	dir := t.TempDir()
	d.GlobalPath = filepath.Join(dir, "global.toml")
	d.KeysPath = filepath.Join(dir, "keys.toml")
	d.clientFor(root)
	built := &[]string{}
	d.NewProvider = func(apiKey, model string) models.Provider {
		*built = append(*built, apiKey+" "+model)
		return p
	}
	writeGlobal(t, d, root, extra)
	return built
}

// writeGlobal writes a global.toml that watches root and adds extra, and a
// keys.toml whose default key is key-1.
func writeGlobal(t *testing.T, d *Daemon, root, extra string) {
	t.Helper()
	writeSettings(t, d.GlobalPath, fmt.Sprintf("%s\nwatch = [%q]\n", extra, root))
	writeSettings(t, d.KeysPath, `default = "key-1"`)
}

func writeSettings(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// replaceKey changes key-1 to key-2 in keys.toml.
func replaceKey(t *testing.T, d *Daemon) {
	t.Helper()
	writeSettings(t, d.KeysPath, strings.Replace(mustRead(t, d.KeysPath), "key-1", "key-2", 1))
}

func TestRunUsesKeyNamedInGlobal(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, `key = "acme"`)
	writeSettings(t, d.KeysPath, "default = \"key-1\"\nacme = \"key-2\"")

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if fmt.Sprint(*built) != "[key-2 claude-haiku-5-5]" {
		t.Errorf("built %v, want one provider with acme's key", *built)
	}
	if p.calls() != 1 {
		t.Errorf("calls = %d, want 1", p.calls())
	}
}

// A person may paste the key itself into global.toml's key. The daemon then
// finds no key by that name, and says so without repeating what was pasted.
func TestRunMissingKeyNameIsConfigError(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, `key = "sk-pasted"`)

	step(t, d, start)
	step(t, d, start.Add(quiet))

	if p.calls() != 0 || len(d.clients) != 0 || len(*built) != 0 {
		t.Errorf("calls = %d, clients %v, built %v; want none", p.calls(), d.clients, *built)
	}
	errs := d.Snapshot().ConfigErrors
	if len(errs) != 1 || !strings.HasPrefix(errs[0], d.KeysPath+": ") {
		t.Errorf("config errors = %q, want one for keys.toml", errs)
	}
	events := eventsOfKind(t, d, journal.KindConfigError)
	if len(events) != 1 || events[0].Rel != "keys.toml" {
		t.Errorf("journaled %+v, want one config error for keys.toml", events)
	}
	if strings.Contains(fmt.Sprint(errs), "sk-pasted") || strings.Contains(mustRead(t, d.JournalPath), "sk-pasted") {
		t.Error("the pasted text reached status or the journal")
	}
}

// A keys.toml that can't be read or doesn't parse leaves the daemon on the
// key it loaded last, as a broken global.toml leaves it on the last
// settings, and status reports the file.
func TestRunKeepsLastKeyWhileKeysIsBroken(t *testing.T) {
	for name, breakKeys := range map[string]func(path string) error{
		"removed":       os.Remove,
		"doesn't parse": func(path string) error { return os.WriteFile(path, []byte("default = [[["), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			makeCatalog(t, root)
			writeFile(t, root, "a.md", body("a"))
			d, p := newDaemon(t, root)
			built := useGlobal(t, d, p, root, "")
			step(t, d, start)
			if err := breakKeys(d.KeysPath); err != nil {
				t.Fatal(err)
			}

			step(t, d, start.Add(quiet))

			if p.calls() != 1 || len(*built) != 0 {
				t.Errorf("calls = %d, built %v; want one call with the last key", p.calls(), *built)
			}
			errs := d.Snapshot().ConfigErrors
			if len(errs) != 1 || !strings.HasPrefix(errs[0], d.KeysPath+": ") {
				t.Errorf("config errors = %q, want one for keys.toml", errs)
			}
		})
	}
}

func TestRunRereadsGlobal(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.txt", body("b"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, `exclude = ["**/*.txt"]`)

	step(t, d, start)
	if text := catalogText(t, root); strings.Contains(text, "b.txt") {
		t.Fatalf("b.txt listed before the change:\n%s", text)
	}

	writeGlobal(t, d, root, `exclude = ["**/*.md"]`)
	step(t, d, start.Add(time.Minute))

	text := catalogText(t, root)
	entry(t, text, "b.txt")
	if strings.Contains(text, "a.md") {
		t.Errorf("a.md still listed after the change:\n%s", text)
	}
}

func TestRunFollowsNewWatchFolder(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()
	makeCatalog(t, second)
	writeFile(t, second, "a.md", body("a"))
	d, p := newDaemon(t, first)
	useGlobal(t, d, p, first, "")

	step(t, d, start)
	assertNoCatalog(t, second)

	writeGlobal(t, d, second, "")
	step(t, d, start.Add(time.Minute))
	entry(t, catalogText(t, second), "a.md")
}

// An unparsable global.toml leaves the daemon on the last settings that
// loaded.
func TestRunKeepsLastGoodGlobal(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.txt", body("b"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, `exclude = ["**/*.txt"]`)
	step(t, d, start)
	if err := os.WriteFile(d.GlobalPath, []byte("include = [[["), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "c.md", body("c"))

	step(t, d, start.Add(time.Minute))
	step(t, d, start.Add(2*time.Minute))

	catalog := catalogText(t, root)
	entry(t, catalog, "c.md")
	if strings.Contains(catalog, "b.txt") {
		t.Errorf("fell back to the defaults:\n%s", catalog)
	}
	if d.keys[settings.DefaultKeyName] != "key-1" || d.Global.Model != "claude-haiku-5-5" {
		t.Errorf("global = %+v, want the last good one", d.Global)
	}
	events := eventsOfKind(t, d, journal.KindConfigError)
	if len(events) != 1 || events[0].Dir != filepath.Dir(d.GlobalPath) || events[0].Rel != "global.toml" {
		t.Fatalf("config errors = %+v, want one for global.toml", events)
	}
	if _, ok := d.ConfigErrors()[d.GlobalPath]; !ok {
		t.Errorf("ConfigErrors = %v, want global.toml", d.ConfigErrors())
	}

	writeGlobal(t, d, root, `exclude = ["**/*.txt"]`)
	step(t, d, start.Add(3*time.Minute))
	if errs := d.ConfigErrors(); len(errs) != 0 {
		t.Errorf("ConfigErrors after the fix = %v", errs)
	}
}

// While a catalog's config.toml is broken, the catalog keeps its last good
// settings, but a new exclusion in global.toml still applies.
func TestGlobalExcludeAppliesWhileCatalogConfigBroken(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, ".catalog/config.toml", "exclude = [\"skip.md\"]\n")
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "secret.md", body("secret"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	step(t, d, start)
	entry(t, catalogText(t, root), "secret.md")
	writeFile(t, root, ".catalog/config.toml", "exclude = [[[\n")
	writeGlobal(t, d, root, `exclude = ["secret.md"]`)

	step(t, d, start.Add(time.Minute))

	text := catalogText(t, root)
	entry(t, text, "a.md")
	if strings.Contains(text, "secret.md") {
		t.Errorf("secret.md still listed after global.toml excluded it:\n%s", text)
	}
	if n := len(eventsOfKind(t, d, journal.KindConfigError)); n != 1 {
		t.Errorf("config errors = %d, want 1", n)
	}
}

func TestRunMissingGlobalIsConfigError(t *testing.T) {
	root := t.TempDir()
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	step(t, d, start)
	if err := os.Remove(d.GlobalPath); err != nil {
		t.Fatal(err)
	}

	step(t, d, start.Add(time.Minute))

	if n := len(eventsOfKind(t, d, journal.KindConfigError)); n != 1 {
		t.Errorf("config errors = %d, want 1", n)
	}
	if len(d.Global.Watch) != 1 || d.Global.Watch[0].Path != root {
		t.Errorf("watch = %v, want the last good list", d.Global.Watch)
	}
}

func TestRunRebuildsProviderWhenKeyOrModelChanges(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, "")

	step(t, d, start)
	if len(*built) != 0 {
		t.Fatalf("built %v though nothing changed", *built)
	}

	// Each change is followed by a step with a file to summarize, since the
	// daemon builds a provider only when it summarizes.
	writeGlobal(t, d, root, `model = "claude-other"`)
	writeFile(t, root, "b.md", body("b"))
	step(t, d, start.Add(quiet))
	replaceKey(t, d)
	writeFile(t, root, "c.md", body("c"))
	step(t, d, start.Add(2*quiet))

	want := "[key-1 claude-other key-2 claude-other]"
	if fmt.Sprint(*built) != want {
		t.Errorf("built %v, want %s", *built, want)
	}
	summaries := eventsOfKind(t, d, journal.KindSummary)
	if len(summaries) == 0 {
		t.Error("no summaries")
	}
	// A summary written before its neighbors had one marks its recipe
	// partial after the model's recipe.
	for _, s := range summaries {
		if !strings.HasPrefix(s.Recipe, string(profiler.Recipe("claude-other"))) {
			t.Errorf("summary %+v, want the new model's recipe", s)
		}
	}
}

// A new model ends a pause at once, as a new key does.
func TestRunNewModelEndsPause(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	built := useGlobal(t, d, p, root, "")
	p.fail["a"] = apiError(529)
	step(t, d, start)
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	delete(p.fail, "a")

	writeGlobal(t, d, root, `model = "claude-other"`)
	step(t, d, failedAt.Add(10*time.Second))

	if p.calls() != 2 || fmt.Sprint(*built) != "[key-1 claude-other]" {
		t.Errorf("calls = %d, built %v; want a second call with the new model", p.calls(), *built)
	}
}

// keyedProviders has NewProvider build a separate fake provider for each
// key, so a test can tell which key each request went out under.
type keyedProviders struct {
	byKey map[string]*fakeProvider
	built []string
}

func useKeyedProviders(d *Daemon) *keyedProviders {
	k := &keyedProviders{byKey: map[string]*fakeProvider{}}
	d.NewProvider = func(apiKey, model string) models.Provider {
		k.built = append(k.built, apiKey+" "+model)
		return k.provider(apiKey)
	}
	return k
}

// provider returns the fake provider for apiKey, making it if it's new.
func (k *keyedProviders) provider(apiKey string) *fakeProvider {
	if k.byKey[apiKey] == nil {
		k.byKey[apiKey] = &fakeProvider{fail: map[string]error{}}
	}
	return k.byKey[apiKey]
}

// useSettings makes the daemon reread global.toml and keys.toml, written in
// a new folder with the given text.
func useSettings(t *testing.T, d *Daemon, global, keys string) {
	t.Helper()
	dir := t.TempDir()
	d.GlobalPath = filepath.Join(dir, "global.toml")
	d.KeysPath = filepath.Join(dir, "keys.toml")
	writeSettings(t, d.GlobalPath, global)
	writeSettings(t, d.KeysPath, keys)
}

// twoFolders makes catalogs a and b in a new folder, with x.md in a and y.md
// in b, and returns their paths.
func twoFolders(t *testing.T) (a, b string) {
	t.Helper()
	root := t.TempDir()
	a, b = filepath.Join(root, "a"), filepath.Join(root, "b")
	makeCatalog(t, a)
	makeCatalog(t, b)
	writeFile(t, a, "x.md", body("x"))
	writeFile(t, b, "y.md", body("y"))
	return a, b
}

// watchWithKeys writes a global.toml watch table that gives each folder in
// folders the key after it.
func watchWithKeys(folderKeys ...string) string {
	var entries []string
	for i := 0; i+1 < len(folderKeys); i += 2 {
		entries = append(entries, fmt.Sprintf("%q = { key = %q }", folderKeys[i], folderKeys[i+1]))
	}
	return "watch = { " + strings.Join(entries, ", ") + " }"
}

func TestRunUsesEachFoldersKey(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), "one = \"key-one\"\ntwo = \"key-two\"")

	step(t, d, start)
	step(t, d, start.Add(quiet))

	built := slices.Sorted(slices.Values(k.built))
	if want := []string{"key-one claude-haiku-5-5", "key-two claude-haiku-5-5"}; !slices.Equal(built, want) {
		t.Errorf("built %v, want %v", built, want)
	}
	assertNames(t, requestedNames(k.provider("key-one")), "x")
	assertNames(t, requestedNames(k.provider("key-two")), "y")
}

// keysErrors returns the config errors for keys.toml.
func keysErrors(d *Daemon) []string {
	var out []string
	for _, e := range d.Snapshot().ConfigErrors {
		if strings.HasPrefix(e, d.KeysPath+": ") {
			out = append(out, e)
		}
	}
	return out
}

func TestRunMissingKeyStopsOnlyItsFolder(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), `one = "key-one"`)

	step(t, d, start)
	step(t, d, start.Add(quiet))

	assertNames(t, requestedNames(k.provider("key-one")), "x")
	if fmt.Sprint(k.built) != "[key-one claude-haiku-5-5]" {
		t.Errorf("built %v, want only key-one's provider", k.built)
	}
	if got := entry(t, catalogText(t, b), "y.md"); !strings.Contains(got, "Not summarized yet.") {
		t.Errorf("y.md entry = %q, want it not summarized", got)
	}
	errs := d.Snapshot().ConfigErrors
	if len(errs) != 1 || len(keysErrors(d)) != 1 {
		t.Fatalf("config errors = %q, want one for keys.toml", errs)
	}
	if !strings.Contains(errs[0], b) || strings.Contains(errs[0], a) || strings.Contains(errs[0], "two") {
		t.Errorf("config error = %q, want b's path and neither a's path nor the key's name", errs[0])
	}
}

func TestRunMissingKeyForFolderNotCreatedYet(t *testing.T) {
	a, b := twoFolders(t)
	later := filepath.Join(filepath.Dir(a), "later")
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	useSettings(t, d, watchWithKeys(a, "one", b, "one", later, "two"), `one = "key-one"`)

	step(t, d, start)
	step(t, d, start.Add(quiet))

	errs := keysErrors(d)
	if len(errs) != 1 || !strings.Contains(errs[0], later) {
		t.Errorf("keys.toml errors = %q, want one naming %s", errs, later)
	}
	got := requestedNames(k.provider("key-one"))
	slices.Sort(got)
	assertNames(t, got, "x", "y")
}

// Several missing keys give one config error for keys.toml that names
// every folder asking for one.
func TestRunSeveralMissingKeysJoinInOneError(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	useKeyedProviders(d)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), `other = "key-other"`)

	step(t, d, start)

	errs := keysErrors(d)
	if len(errs) != 1 || !strings.Contains(errs[0], a) || !strings.Contains(errs[0], b) {
		t.Errorf("keys.toml errors = %q, want one naming both folders", errs)
	}
}

// When one folder sets a missing key's name and another takes the same name
// from the top level, the error names both the folder and global.toml.
func TestRunMissingKeyAskedByFolderAndTopLevel(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	useKeyedProviders(d)
	global := "key = \"acme\"\n" + watchWithKeys(a, "acme", b, "")
	useSettings(t, d, global, `other = "key-other"`)

	step(t, d, start)

	errs := keysErrors(d)
	if len(errs) != 1 {
		t.Fatalf("keys.toml errors = %q, want one", errs)
	}
	msg := strings.TrimPrefix(errs[0], d.KeysPath+": ")
	if want := "no key under the name global.toml and the watched folder " + a + " ask for"; msg != want {
		t.Errorf("error = %q, want %q", msg, want)
	}
	if strings.Contains(errs[0], "acme") {
		t.Errorf("error %q holds the key's name", errs[0])
	}
}

func TestNoKeyErrorWording(t *testing.T) {
	g := settings.Global{Key: "top", Watch: []settings.Folder{
		{Path: "/s/a", Key: "one"}, {Path: "/s/b", Key: "one"}, {Path: "/s/c"}, {Path: "/s/d", Key: "top"}, {Path: "/s/e", Key: "top"},
	}}
	for name, want := range map[string]string{
		"one": "no key under the name the watched folders /s/a, /s/b ask for",
		"top": "no key under the name global.toml and the watched folders /s/d, /s/e ask for",
	} {
		if got := noKeyError(g, name).Error(); got != want {
			t.Errorf("noKeyError(%q) = %q, want %q", name, got, want)
		}
	}
	g.Watch = []settings.Folder{{Path: "/s/a", Key: "one"}, {Path: "/s/c"}}
	for name, want := range map[string]string{
		"one": "no key under the name the watched folder /s/a asks for",
		"top": "no key under the name global.toml asks for",
	} {
		if got := noKeyError(g, name).Error(); got != want {
			t.Errorf("noKeyError(%q) = %q, want %q", name, got, want)
		}
	}
}

// Moving a folder to another key takes effect at the next step, and a pause
// that the old key's provider caused doesn't hold up the new one.
func TestRunMovesFolderToNewKey(t *testing.T) {
	a, _ := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	keys := "one = \"key-one\"\ntwo = \"key-two\""
	useSettings(t, d, watchWithKeys(a, "one"), keys)
	step(t, d, start)
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	if got := kinds(t, d, journal.KindPause); len(got) != 1 {
		t.Fatalf("journal = %v, want a pause", got)
	}

	writeSettings(t, d.GlobalPath, watchWithKeys(a, "two"))
	step(t, d, failedAt.Add(10*time.Second))

	assertNames(t, requestedNames(k.provider("key-two")), "x")
	assertNames(t, requestedNames(k.provider("key-one")), "x")
	if d.clients[clientKey{"one", "claude-haiku-5-5"}] != nil {
		t.Error("kept the client for the key no folder uses")
	}
}

// twoKeys is a keys.toml with the keys "one" and "two".
const twoKeys = "one = \"key-one\"\ntwo = \"key-two\""

// A service problem with one key pauses only the catalogs that use it; the
// same step goes on summarizing with the other key.
func TestRunPauseForOneKeyLeavesOthersSummarizing(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), twoKeys)
	step(t, d, start)
	failedAt := start.Add(quiet)

	step(t, d, failedAt)

	assertNames(t, requestedNames(k.provider("key-one")), "x")
	assertNames(t, requestedNames(k.provider("key-two")), "y")
	if got := entry(t, catalogText(t, b), "y.md"); !strings.Contains(got, summaryOf("y")) {
		t.Errorf("y.md entry = %q, want its summary", got)
	}
	assertPausedUntil(t, d, a, failedAt.Add(time.Minute), "529")
}

// Each pause and resume event names a watched folder whose catalogs the
// client serves, so a reader can match them up without the key's name.
func TestRunPauseAndResumeEventsNameFolders(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), twoKeys)
	step(t, d, start)
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	delete(k.provider("key-one").fail, "x")

	step(t, d, failedAt.Add(time.Minute))

	for _, kind := range []string{journal.KindPause, journal.KindResume} {
		events := eventsOfKind(t, d, kind)
		if len(events) != 1 || events[0].Dir != a {
			t.Errorf("%s events = %+v, want one for %s", kind, events, a)
		}
	}
}

// The count of files the model rejected in a row belongs to each client, so
// rejections under one key don't make another key's service look broken.
func TestRunRejectionsCountPerClient(t *testing.T) {
	a, b := twoFolders(t)
	writeFile(t, a, "w.md", body("w"))
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	for _, name := range []string{"w", "x"} {
		k.provider("key-one").fail[name] = apiError(400)
	}
	k.provider("key-two").fail["y"] = apiError(400)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), twoKeys)
	step(t, d, start)

	step(t, d, start.Add(quiet))

	if got := kinds(t, d, journal.KindPause, journal.KindFailure); fmt.Sprint(got) != "[failure failure failure]" {
		t.Errorf("journal = %v, want [failure failure failure]", got)
	}
	if s := d.Snapshot(); len(s.Pauses) != 0 {
		t.Errorf("pauses = %+v, want none", s.Pauses)
	}
}

// A pause stays with the client that caused it. A folder moved to another
// key summarizes at once, while a folder still on the old key waits out the
// pause.
func TestRunPauseStaysWithOldKeyWhenFolderMoves(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, watchWithKeys(a, "one", b, "one"), twoKeys)
	step(t, d, start)
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	var dirs []string
	for _, e := range eventsOfKind(t, d, journal.KindPause) {
		dirs = append(dirs, e.Dir)
	}
	if want := []string{a, b}; !slices.Equal(dirs, want) {
		t.Fatalf("pause events for %v, want %v", dirs, want)
	}

	writeSettings(t, d.GlobalPath, watchWithKeys(a, "two", b, "one"))
	step(t, d, failedAt.Add(10*time.Second))

	assertNames(t, requestedNames(k.provider("key-two")), "x")
	assertNames(t, requestedNames(k.provider("key-one")), "x")
	assertPausedUntil(t, d, b, failedAt.Add(time.Minute), "529")
}

// A person may paste a key itself into a watched folder's key. The daemon
// then finds no key by that name and says so without repeating what was
// pasted.
func TestRunPastedKeyNameNeverShown(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	useKeyedProviders(d)
	useSettings(t, d, watchWithKeys(a, "sk-ant-example", b, "one"), `one = "key-one"`)

	step(t, d, start)
	step(t, d, start.Add(quiet))

	s := d.Snapshot()
	if len(keysErrors(d)) != 1 {
		t.Fatalf("config errors = %q, want one for keys.toml", s.ConfigErrors)
	}
	for where, text := range map[string]string{
		"config errors": strings.Join(s.ConfigErrors, "\n"),
		"the journal":   mustRead(t, d.JournalPath),
		"status":        control.Format(s, ""),
	} {
		if strings.Contains(text, "sk-ant-example") {
			t.Errorf("the pasted text reached %s:\n%s", where, text)
		}
	}
}

func TestRunUnusedKeyNotKept(t *testing.T) {
	root := t.TempDir()
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	writeSettings(t, d.KeysPath, "default = \"key-1\"\nspare = \"key-spare\"")

	step(t, d, start)

	if _, ok := d.keys["spare"]; ok || d.keys[settings.DefaultKeyName] != "key-1" {
		t.Errorf("kept %d keys, want only the default one", len(d.keys))
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunStepsOnEachTick(t *testing.T) {
	root := t.TempDir()
	d, _ := newDaemon(t, root)
	crawls := 0
	d.FS = func(dir string) fs.FS {
		if dir == root {
			crawls++
		}
		return os.DirFS(dir)
	}

	runTicks(t, d, start, start.Add(time.Minute), start.Add(2*time.Minute))

	if crawls != 3 {
		t.Errorf("crawls = %d, want 3: one at the start and one per tick", crawls)
	}
}

func TestRunReturnsWhenContextEnds(t *testing.T) {
	d, _ := newDaemon(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)

	go func() { done <- d.Run(ctx, fixedClock(start), make(chan time.Time)) }()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't return after its context ended")
	}
}

// cancelingProvider ends the run's context in the middle of a request, as a
// SIGTERM would, and fails the request with the context's error.
type cancelingProvider struct {
	cancel context.CancelFunc
	calls  int
}

func (c *cancelingProvider) Complete(ctx context.Context, _ models.Request) (models.Response, error) {
	c.calls++
	c.cancel()
	return models.Response{}, ctx.Err()
}

// A request cut short by shutdown is not the service failing.
func TestRunStopsWithoutPausingWhenContextEnds(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, _ := newDaemon(t, root)
	step(t, d, start)
	ctx, cancel := context.WithCancel(context.Background())
	c := &cancelingProvider{cancel: cancel}
	setProvider(d, c)

	if err := d.Run(ctx, fixedClock(start.Add(quiet)), make(chan time.Time)); err != nil {
		t.Fatalf("Run = %v", err)
	}

	if c.calls != 1 {
		t.Errorf("calls = %d, want 1", c.calls)
	}
	if n := len(eventsOfKind(t, d, journal.KindPause)); n != 0 {
		t.Errorf("pause events = %d, want 0", n)
	}
}

// When a ctx ends between two files, Run summarizes no more of them.
func TestRunStopsSummarizingWhenContextEnds(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, p := newDaemon(t, root)
	step(t, d, start)
	ctx, cancel := context.WithCancel(context.Background())
	setProvider(d, providerFunc(func(ctx context.Context, req models.Request) (models.Response, error) {
		defer cancel()
		return p.Complete(ctx, req)
	}))

	if err := d.Run(ctx, fixedClock(start.Add(quiet)), make(chan time.Time)); err != nil {
		t.Fatalf("Run = %v", err)
	}

	if p.calls() != 1 {
		t.Errorf("calls = %d, want 1", p.calls())
	}
}

type providerFunc func(context.Context, models.Request) (models.Response, error)

func (f providerFunc) Complete(ctx context.Context, req models.Request) (models.Response, error) {
	return f(ctx, req)
}

func TestRunLogsStepErrorsAndGoesOn(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, p := newDaemon(t, root)
	var logged bytes.Buffer
	d.Log = log.New(&logged, "", 0)
	step(t, d, start)
	d.JournalPath = filepath.Join(t.TempDir(), "missing", "journal.jsonl")

	step(t, d, start.Add(quiet))

	if p.calls() != 1 {
		t.Errorf("calls = %d, want 1: Run stops summarizing after an error", p.calls())
	}
	if !strings.Contains(logged.String(), "journal.jsonl") {
		t.Errorf("log = %q, want the journal error", logged.String())
	}

	logged.Reset()
	_ = d.Store.Close()
	step(t, d, start.Add(quiet+time.Minute))
	if !strings.Contains(logged.String(), "closed") {
		t.Errorf("log = %q, want the Store error", logged.String())
	}
}

func TestRunWithoutLogDropsErrors(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	d, _ := newDaemon(t, root)
	_ = d.Store.Close()

	step(t, d, start)
}

// Fixing the API key ends a pause at once, however long the backoff had
// grown, but changing nothing doesn't.
func TestRunNewKeyEndsPause(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	d, p := newDaemon(t, root)
	useGlobal(t, d, p, root, "")
	p.fail["a"] = apiError(401)
	step(t, d, start)
	failedAt := start.Add(quiet)
	step(t, d, failedAt)
	delete(p.fail, "a")

	step(t, d, failedAt.Add(10*time.Second))
	if p.calls() != 1 {
		t.Fatalf("calls with the same key = %d, want 1", p.calls())
	}

	replaceKey(t, d)
	step(t, d, failedAt.Add(20*time.Second))

	if p.calls() != 2 {
		t.Errorf("calls after the new key = %d, want 2", p.calls())
	}
	// The pause went with the old key's client, and the new client never
	// paused, so it has nothing to resume.
	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != "[pause]" {
		t.Errorf("journal = %v, want [pause]", got)
	}
}

// fakeTime is a clock that moves only when the test moves it.
type fakeTime struct{ now time.Time }

func (f *fakeTime) clock() time.Time { return f.now }

// A long backlog doesn't hold up crawling: when a tick arrives while Run is
// summarizing, Run crawls before it summarizes the next file.
func TestRunCrawlsDuringBacklog(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	makeCatalog(t, proj)
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		writeFile(t, proj, name+".md", body(name))
	}
	d, p := newDaemon(t, root)
	step(t, d, start)
	crawls := 0
	d.FS = func(dir string) fs.FS {
		if dir == root {
			crawls++
		}
		return os.DirFS(dir)
	}
	clock := &fakeTime{now: start.Add(quiet)}
	tick := make(chan time.Time, 1)
	var crawlsSeen []int
	setProvider(d, providerFunc(func(ctx context.Context, req models.Request) (models.Response, error) {
		crawlsSeen = append(crawlsSeen, crawls)
		clock.now = clock.now.Add(20 * time.Second)
		if len(crawlsSeen) == 2 {
			tick <- clock.now
			close(tick)
		}
		return p.Complete(ctx, req)
	}))

	if err := d.Run(context.Background(), clock.clock, tick); err != nil {
		t.Fatalf("Run = %v", err)
	}

	// Five first summaries, then the updates of a through d.
	if got := fmt.Sprint(crawlsSeen); got != "[1 1 2 2 2 2 2 2 2]" {
		t.Errorf("crawls before each call = %s, want [1 1 2 2 2 2 2 2 2]", got)
	}
}

// A pause counts from the tick that started the step, not from the moment
// the service failed, so a one-minute pause ends on the next tick.
func TestRunPauseCountsFromTick(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	writeFile(t, root, "a.md", body("a"))
	writeFile(t, root, "b.md", body("b"))
	d, p := newDaemon(t, root)
	step(t, d, start)
	stepAt := start.Add(quiet)
	clock := &fakeTime{now: stepAt}
	calls := 0
	tick := make(chan time.Time, 1)
	setProvider(d, providerFunc(func(ctx context.Context, req models.Request) (models.Response, error) {
		calls++
		clock.now = clock.now.Add(30 * time.Second)
		if calls == 2 {
			tick <- stepAt.Add(time.Minute)
			close(tick)
			return models.Response{}, apiError(529)
		}
		return p.Complete(ctx, req)
	}))

	if err := d.Run(context.Background(), clock.clock, tick); err != nil {
		t.Fatalf("Run = %v", err)
	}

	if calls != 4 {
		t.Errorf("calls = %d, want 4: a, b failing 30s into the step, then b and the update of a on the next tick", calls)
	}
	if got := kinds(t, d, journal.KindPause, journal.KindResume); fmt.Sprint(got) != "[pause resume]" {
		t.Errorf("journal = %v, want [pause resume]", got)
	}
}

func TestRunPausesOnThirdRejectionInARow(t *testing.T) {
	root := t.TempDir()
	makeCatalog(t, root)
	d, p := newDaemon(t, root)
	for _, name := range []string{"a", "b", "c"} {
		writeFile(t, root, name+".md", body(name))
		p.fail[name] = apiError(400)
	}
	step(t, d, start)
	step(t, d, start.Add(quiet))

	if got := kinds(t, d, journal.KindPause, journal.KindFailure); fmt.Sprint(got) != "[failure failure pause]" {
		t.Errorf("journal = %v, want [failure failure pause]", got)
	}
	assertPausedUntil(t, d, root, start.Add(quiet+time.Minute), "rejected in a row")
}

// Each client doubles its own pause. A second key's first service problem
// pauses for a minute however many problems the first key has had.
func TestRunBacksOffPerClient(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, watchWithKeys(a, "one", b, "two"), twoKeys)
	step(t, d, start)
	t0 := start.Add(quiet)
	step(t, d, t0)                  // key one fails: paused for 1 minute
	step(t, d, t0.Add(time.Minute)) // key one fails again: paused for 2 more
	writeFile(t, b, "z.md", body("z"))
	k.provider("key-two").fail["z"] = apiError(529)
	step(t, d, t0.Add(time.Minute)) // z is first seen
	t1 := t0.Add(time.Minute + quiet)

	step(t, d, t1) // key one fails a third time, key two fails for the first

	ps := d.Snapshot().Pauses
	if len(ps) != 2 || ps[0].Folder != a || !ps[0].Until.Equal(t1.Add(4*time.Minute)) || ps[1].Folder != b || !ps[1].Until.Equal(t1.Add(time.Minute)) {
		t.Errorf("pauses = %+v, want %s until %v and %s until %v", ps, a, t1.Add(4*time.Minute), b, t1.Add(time.Minute))
	}
}

// Pauses and the events that report them come in sorted order of folder, not
// in the order global.toml lists the folders.
func TestRunReportsFoldersInSortedOrder(t *testing.T) {
	a, b := twoFolders(t)
	d, _ := newDaemon(t)
	k := useKeyedProviders(d)
	k.provider("key-one").fail["x"] = apiError(529)
	useSettings(t, d, fmt.Sprintf("key = %q\nwatch = [%q, %q]", "one", b, a), twoKeys)
	step(t, d, start)
	step(t, d, start.Add(quiet))

	var dirs []string
	for _, e := range eventsOfKind(t, d, journal.KindPause) {
		dirs = append(dirs, e.Dir)
	}
	if want := []string{a, b}; !slices.Equal(dirs, want) {
		t.Errorf("pause events for %v, want %v", dirs, want)
	}
	ps := d.Snapshot().Pauses
	if len(ps) != 2 || ps[0].Folder != a || ps[1].Folder != b {
		t.Errorf("pauses = %+v, want %s then %s", ps, a, b)
	}
}

// With no catalog crawled and no key loaded, status lists the watched
// folders in sorted order, not in the order global.toml lists them.
func TestSnapshotPausesWithNoKeyAnywhereAreSorted(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q, %q]", b, a), "")
	d.keys = nil
	step(t, d, start)

	ps := d.Snapshot().Pauses
	if len(ps) != 2 || ps[0].Folder != a || ps[1].Folder != b {
		t.Errorf("pauses = %+v, want %s then %s", ps, a, b)
	}
}
