package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
