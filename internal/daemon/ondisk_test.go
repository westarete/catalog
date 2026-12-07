package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/settings"
)

// symlink makes a symbolic link at link that points to target.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// caseInsensitive reports whether the file system that holds dir finds a
// file by a name that differs from its own only in case.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	writeFile(t, dir, "probe", "")
	defer func() { _ = os.Remove(filepath.Join(dir, "probe")) }()
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}

func TestOnDisk(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	writeFile(t, notes, "journal/a.md", "")
	symlink(t, notes, filepath.Join(root, "link"))
	// A link listed before notes that points to it must not stand in for
	// it when the path is written in another case.
	symlink(t, notes, filepath.Join(root, "aaa"))
	cases := map[string]string{
		"notes":                                notes,
		"notes/journal":                        filepath.Join(notes, "journal"),
		"link/journal":                         filepath.Join(notes, "journal"),
		"notes/missing":                        filepath.Join(notes, "missing"),
		"link/missing":                         filepath.Join(root, "link", "missing"),
		"notes/journal/a.md":                   filepath.Join(notes, "journal", "a.md"),
		filepath.Join("..", "relative", "dir"): filepath.Join("..", "relative", "dir"),
	}
	if caseInsensitive(t, root) {
		cases["NOTES/Journal"] = filepath.Join(notes, "journal")
	}
	for path, want := range cases {
		if !strings.HasPrefix(path, "..") {
			path = filepath.Join(root, path)
		}
		if got := OnDisk(path); got != want {
			t.Errorf("OnDisk(%s) = %s, want %s", path, got, want)
		}
	}
}

// If a folder above path can't be listed, OnDisk can't learn the name each
// part is listed under, but it still resolves symbolic links, so a watched
// folder written through a link keeps its key and its patterns.
func TestOnDiskResolvesLinksWhenAParentCantBeListed(t *testing.T) {
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	notes := filepath.Join(locked, "notes")
	writeFile(t, notes, "a.md", "")
	link := filepath.Join(root, "link")
	symlink(t, notes, link)
	chmod(t, locked, 0o311)

	if got := OnDisk(link); got != notes {
		t.Errorf("OnDisk(%s) = %s, want %s", link, got, notes)
	}
}

// If a folder that was missing when global.toml last loaded later becomes
// a link to another watched folder, global.toml fails, and the daemon
// crawls with the settings that loaded last, resolved on disk again. It
// crawls the folder once, with the entry that comes first.
func TestCrawlResolvesLastGoodSettingsAgain(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	b := filepath.Join(root, "b")
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("[watch]\n%q = { key = \"bee\" }\n%q = {}", b, notes), "default = \"key-1\"\nbee = \"key-2\"")
	crawl(t, d, start)
	symlink(t, notes, b)

	crawl(t, d, start.Add(time.Minute))

	want := "parse global.toml: watch lists the folder " + notes + " more than once"
	if got := d.ConfigErrors()[d.GlobalPath]; got != want {
		t.Errorf("config error = %q, want %q", got, want)
	}
	if !slices.Equal(d.crawled, []string{notes}) {
		t.Errorf("crawled = %v, want [%s]", d.crawled, notes)
	}
	if want := []settings.Folder{{Path: notes, Key: "bee"}}; !reflect.DeepEqual(d.Global.Watch, want) {
		t.Errorf("watch = %+v, want %+v", d.Global.Watch, want)
	}
	if got := d.settingsFor(notes).KeyName; got != "bee" {
		t.Errorf("key name = %q, want the first entry's", got)
	}

	// Going on with fewer entries doesn't drop the keys the other entries
	// use: keys.toml isn't read again until global.toml loads, so a key
	// dropped now would stay missing when the link goes away.
	writeSettings(t, d.GlobalPath, "model = [[[")
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	crawl(t, d, start.Add(2*time.Minute))

	if d.keys[settings.DefaultKeyName] != "key-1" {
		t.Errorf("default key dropped while global.toml fails")
	}
	if got := d.pauses(); len(got) != 0 {
		t.Errorf("pauses = %+v, want none", got)
	}
}

// When global.toml fails for another reason, and two entries in the
// settings that loaded last have become one folder on disk, the config
// error says so too, since the second entry's settings no longer apply.
func TestCrawlReportsDuplicateInLastGoodSettings(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	b := filepath.Join(root, "b")
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q, %q]", notes, b), `default = "key-1"`)
	crawl(t, d, start)
	writeSettings(t, d.GlobalPath, "model = [[[")
	symlink(t, notes, b)

	crawl(t, d, start.Add(time.Minute))

	got := d.ConfigErrors()[d.GlobalPath]
	want := `parse global.toml: line 1 (last key "model"): not valid TOML; parse global.toml: watch lists the folder ` + notes + " more than once"
	if got != want {
		t.Errorf("config error = %q, want %q", got, want)
	}
}

// A duplicate that joins an error global.toml already had is journaled the
// first time it appears, as its own config error, and not again while it
// persists.
func TestCrawlJournalsDuplicateAddedToAnotherError(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	b := filepath.Join(root, "b")
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q, %q]", notes, b), `default = "key-1"`)
	crawl(t, d, start)
	writeSettings(t, d.GlobalPath, "model = [[[")
	crawl(t, d, start.Add(time.Minute))
	symlink(t, notes, b)

	crawl(t, d, start.Add(2*time.Minute))
	crawl(t, d, start.Add(3*time.Minute))

	var typos, duplicates []string
	for _, e := range eventsOfKind(t, d, journal.KindConfigError) {
		switch {
		case e.Rel != settings.GlobalFile:
		case strings.Contains(e.Error, "more than once"):
			duplicates = append(duplicates, e.Error)
		default:
			typos = append(typos, e.Error)
		}
	}
	want := "parse global.toml: watch lists the folder " + notes + " more than once"
	if !slices.Equal(duplicates, []string{want}) {
		t.Errorf("duplicate events = %q, want one: %q", duplicates, want)
	}
	if len(typos) != 1 {
		t.Errorf("other global.toml events = %q, want one", typos)
	}
}

// When global.toml fails only because two entries are one folder on disk,
// the error says so once.
func TestCrawlReportsDuplicateOnce(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	b := filepath.Join(root, "b")
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q, %q]", notes, b), `default = "key-1"`)
	crawl(t, d, start)
	symlink(t, notes, b)

	crawl(t, d, start.Add(time.Minute))

	want := "parse global.toml: watch lists the folder " + notes + " more than once"
	if got := d.ConfigErrors()[d.GlobalPath]; got != want {
		t.Errorf("config error = %q, want %q", got, want)
	}
}

// While global.toml fails, the daemon spells the settings that loaded last
// on disk again from the folders as written, so a watched folder written
// through a link follows the link to where it points now.
func TestCrawlFollowsMovedLinkWhileGlobalFails(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	makeCatalog(t, a)
	makeCatalog(t, b)
	link := filepath.Join(root, "link")
	symlink(t, a, link)
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q]", link), `default = "key-1"`)
	crawl(t, d, start)
	writeSettings(t, d.GlobalPath, "model = [[[")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, b, link)

	crawl(t, d, start.Add(time.Minute))

	if !slices.Equal(d.crawled, []string{b}) {
		t.Errorf("crawled = %v, want [%s]", d.crawled, b)
	}
}

// A watched folder written through a symbolic link is crawled at the folder
// the link points to, so its catalogs have the paths they would have if
// global.toml named the folder itself.
func TestCrawlWatchedFolderThroughSymlink(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	writeFile(t, notes, "a.md", body("a"))
	link := filepath.Join(root, "link")
	symlink(t, notes, link)
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q]", link), `default = "key-1"`)

	once(t, d, start)

	if !slices.Equal(d.crawled, []string{notes}) {
		t.Errorf("crawled = %v, want [%s]", d.crawled, notes)
	}
	entry(t, catalogText(t, notes), "a.md")
}

// nestedClient sets up the case the two tests below share: a watched
// folder Clients, with a catalog at Clients/Acme/site, and a second watched
// folder that global.toml writes as acme, the path to Clients/Acme, with
// its own key and an exclude pattern for site/contracts/private. It returns
// the catalog's folder.
func nestedClient(t *testing.T, d *Daemon, root, acme string) string {
	t.Helper()
	clients := filepath.Join(root, "Clients")
	site := filepath.Join(clients, "Acme", "site")
	makeCatalog(t, site)
	writeFile(t, site, "contracts/private/a.md", body("a"))
	writeFile(t, site, "b.md", body("b"))
	global := fmt.Sprintf("[watch]\n%q = {}\n%q = { key = \"acme\", exclude = [\"site/contracts/private/**\"] }", clients, acme)
	useSettings(t, d, global, "default = \"key-1\"\nacme = \"key-acme\"")
	return site
}

// assertAcmeSettings checks that the crawl recorded the catalog in site
// once, with the nested watched folder's key, and that the daemon never sent
// the file the nested folder excludes.
func assertAcmeSettings(t *testing.T, d *Daemon, p *fakeProvider, site string) {
	t.Helper()
	if !slices.Equal(d.crawled, []string{site}) {
		t.Errorf("crawled = %v, want [%s]", d.crawled, site)
	}
	if got := d.settingsFor(site).KeyName; got != "acme" {
		t.Errorf("key name = %q, want the nested watched folder's", got)
	}
	assertNames(t, requestedNames(p), "b")
	if text := catalogText(t, site); strings.Contains(text, "private/a.md") {
		t.Errorf("catalog lists a file the nested watched folder excludes:\n%s", text)
	}
}

// A watched folder inside another, written through a symbolic link, still
// gives the catalogs inside it its key and its patterns, and the crawl
// doesn't record those catalogs a second time under the link's path.
func TestCrawlNestedWatchedFolderThroughSymlink(t *testing.T) {
	root := t.TempDir()
	d, p := newDaemon(t)
	link := filepath.Join(root, "acme")
	site := nestedClient(t, d, root, link)
	symlink(t, filepath.Join(root, "Clients", "Acme"), link)

	once(t, d, start)

	assertAcmeSettings(t, d, p, site)
}

// On a file system that ignores case, a watched folder written in another
// case is still the folder on disk, with its key and its patterns.
func TestCrawlNestedWatchedFolderInOtherCase(t *testing.T) {
	root := t.TempDir()
	if !caseInsensitive(t, root) {
		t.Skip("the temporary folder's file system tells names apart by case")
	}
	d, p := newDaemon(t)
	site := nestedClient(t, d, root, filepath.Join(root, "clients", "acme"))

	once(t, d, start)

	assertAcmeSettings(t, d, p, site)
}

// Two entries in watch that are one folder on disk fail global.toml, and
// the daemon keeps the settings that loaded last.
func TestCrawlRefusesFolderWatchedTwiceOnDisk(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	makeCatalog(t, notes)
	link := filepath.Join(root, "link")
	symlink(t, notes, link)
	d, _ := newDaemon(t)
	useSettings(t, d, fmt.Sprintf("watch = [%q]", notes), `default = "key-1"`)
	crawl(t, d, start)

	writeSettings(t, d.GlobalPath, fmt.Sprintf("watch = [%q, %q]", notes, link))
	crawl(t, d, start.Add(time.Minute))

	want := "parse global.toml: watch lists the folder " + notes + " more than once"
	if got := d.ConfigErrors()[d.GlobalPath]; got != want {
		t.Errorf("config error = %q, want %q", got, want)
	}
	if len(d.Global.Watch) != 1 || d.Global.Watch[0].Path != notes {
		t.Errorf("watch = %v, want the settings that loaded last", d.Global.Watch)
	}
	if !slices.Equal(d.crawled, []string{notes}) {
		t.Errorf("crawled = %v, want [%s]", d.crawled, notes)
	}
}
