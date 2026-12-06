# Settings for Each Watched Folder Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let each folder in `watch` set its own `key`, `model`, `include`, and `exclude`, with a model client and a pause for each key and model in use.

**Architecture:** The settings package parses `watch` in either form into a list of `Folder` values and works out each catalog's settings (`Resolved`) from the levels that contain it. The daemon records a `Resolved` for each catalog it crawls, crawls each catalog once, and keeps a `client` for each pair of key name and model, each with its own pause. Status and the journal name watched folders, never keys.

**Tech Stack:** Go, BurntSushi/toml v1.6.0, Gremlins 0.6.0 for mutation testing.

**Spec:** [docs/superpowers/specs/2026-12-06-watched-folder-settings-design.md](../specs/2026-12-06-watched-folder-settings-design.md)

## Global Constraints

- No status line, error, log line, or journal entry holds a key, a key's name, or the value of any `key` setting. Watched folders' paths may appear, as they do today.
- An error about `global.toml` never quotes text from the file except a watched folder's path.
- The built-in defaults stay: model `claude-haiku-5-5`, key name `default`.
- Status keeps these exact texts: `(key set)`, `(no key)`, lines that start `Not summarizing: ` and `Summarizing paused until <time>: `.
- Use the project's words: "watched folder" (not "tree"), "summary", and "update" for writing a summary again.
- Write file modes in octal.
- Keep `gosec` on; a deliberate exception gets `//nolint:gosec` with a reason.
- Run `make test` before every commit, and `make markdown` after editing any `.md` file. Commit on this branch only, with Tim Pope-style messages.

## Review Focus

- A watched folder's pattern without `**/`, such as `private/**` on `~/notes`, must still leave out `~/notes/journal/private/x.md` in a catalog at `~/notes/journal`. If it doesn't, the daemon sends a private file to the model service. Pinned in Task 3.
- An edit to `global.toml` that moves a folder to another key takes effect at the next crawl, and the old key's pause doesn't carry over to the new key. Pinned in Task 5.
- A watched folder that doesn't exist yet, and asks for a key `keys.toml` doesn't have, gives a config error naming the folder and doesn't stop the other folders. Pinned in Task 5.
- A key name that is really a pasted API key, such as `key = "sk-ant-example"` in a folder's entry, never appears in status, a config error, or the journal. Pinned in Tasks 5 and 7.
- The same folder written two ways (`~/src`, `/Users/x/src/`) fails `global.toml`, and the daemon keeps using the last settings that loaded. Pinned in Task 2.

---

### Task 1: Patterns that match from a folder above the catalog

**Files:**

- Modify: `internal/trees/trees.go` (`Members`, `isMember`, `matchesAny`)
- Test: `internal/trees/trees_test.go`
- Modify callers so the build passes: `internal/daemon/crawl.go` (`crawlCatalog` wraps today's strings with `trees.Patterns`)

**Interfaces:**

- Produces:
  - `type Pattern struct { Glob, Prefix string }`: `Glob` is matched against the file's path from the folder the pattern belongs to; `Prefix` is the slash path from that folder to the catalog's folder, `""` when they're the same.
  - `func (p Pattern) Matches(rel string) bool`: `Match(p.Glob, path.Join(p.Prefix, rel))`, or `Match(p.Glob, rel)` when `Prefix` is `""`.
  - `func Patterns(globs []string) []Pattern`: each glob with an empty `Prefix`.
  - `func Members(catalog fs.FS, include, exclude []Pattern, nested []string) ([]string, error)`

- [ ] **Step 1: Write the failing tests**

`TestPatternMatchesFromItsFolder`: `Pattern{Glob: "journal/private/**", Prefix: "journal"}.Matches("private/a.md")` is true, `.Matches("a.md")` is false; `Pattern{Glob: "private/**"}.Matches("private/a.md")` is true. `TestMembersWithPrefixedExclude`: a catalog with `private/a.md` and `b.md`, include `Patterns([]string{"**/*.md"})`, exclude `[]Pattern{{Glob: "journal/private/**", Prefix: "journal"}}` returns `["b.md"]`.

- [ ] **Step 2: Run `go test ./internal/trees/` and see them fail to compile**

- [ ] **Step 3: Add `Pattern`, `Matches`, and `Patterns`, and change `Members` to take `[]Pattern`. Update `crawlCatalog` to pass `trees.Patterns(g.include)` and `trees.Patterns(g.exclude)`.**

- [ ] **Step 4: Run `make test`; all pass**

- [ ] **Step 5: Commit**

### Task 2: Parse `watch` as a list or a table of folders

**Files:**

- Create: `internal/settings/folders.go`
- Modify: `internal/settings/settings.go` (`Global.Watch`, `globalFile.Watch`, `ParseGlobal`), `internal/settings/unknown.go` (`unknownKeyError`, `keyLine`)
- Test: `internal/settings/folders_test.go`, `internal/settings/unknown_test.go`
- Modify callers so the build passes: `internal/daemon/crawl.go` (`Crawl` ranges over `Folder.Path`), `cmd/catalog/init.go` (`watchLine`), `cmd/catalog/main.go` (`runOnce` sets `g.Watch = []settings.Folder{{Path: abs}}` for now; Task 7 replaces it), and test helpers that build a `Global`.

**Interfaces:**

- Produces:
  - `type Folder struct { Path, Key, Model string; Include, Exclude []string }`. `Path` has `~` expanded and is cleaned when it's absolute, and is kept as written when it's relative, so the crawl can report it as today.
  - `Global.Watch []Folder`
  - `folderKeys = map[string]bool{"key": true, "model": true, "include": true, "exclude": true}`
  - `unknownKeyError(file string, data []byte, md toml.MetaData, known func(toml.Key) map[string]bool) error`: `known` picks the names to suggest from for the unknown key's path. For `global.toml`, a path of three parts starting with `watch` gets `folderKeys`, and anything else gets `globalKeys`. For a catalog's config, always `catalogKeys`.

- [ ] **Step 1: Write the failing tests**

In `folders_test.go`:

- `TestWatchListMeansEmptyEntries`: `watch = ["~/a", "/b"]` and `watch = { "~/a" = {}, "/b" = {} }` give equal `Watch` values, each `Folder` with only `Path` set, in the list's order for the list and sorted by `Path` for the table.
- `TestWatchEntrySettings`: `watch = { "/a" = { key = "k", model = "m", include = ["i"], exclude = ["e"] } }` gives `Folder{Path: "/a", Key: "k", Model: "m", Include: ["i"], Exclude: ["e"]}`.
- `TestWatchInlineTableAcrossLines`: the spec's multi-line example, with a comment inside the braces and a trailing comma, parses.
- `TestWatchEntryUnknownKey`: `watch = { "/a" = { kye = "k" } }` gives an error containing `line 1: unknown key; did you mean key?`. The same with `kye` on its own line of a multi-line table gives that line's number.
- `TestWatchEntryNotATable`: `"[watch]\n\"/a\" = {}\nexclude = [\"x\"]\n"` fails with `a value has the wrong type`.
- `TestWatchWrongType`: `watch = "/a"` fails with `watch takes a list of folders or a table of folders`.
- `TestWatchSameFolderTwice`: each of `watch = ["~/a", "~/a/"]`, `watch = ["~/a", "<home>/a"]`, and `watch = { "~/a" = {}, "<home>/a" = {} }` fails with an error containing `<home>/a` and `more than once`.
- `TestWatchEmptyFolderSkipped`: `watch = ["", "/a"]` gives one `Folder`, `/a`.
- `TestWatchEmptyKeyAndModelUnset`: `watch = { "/a" = { key = "", model = "" } }` gives empty `Key` and `Model`.
- `TestWatchPastedKeyNotQuoted`: `watch = { "/a" = { "sk-ant-example" = "x" } }` fails, and the error doesn't contain `sk-ant-example`.

Update `TestParseGlobalWatchList` in `settings_test.go` for `[]Folder`.

- [ ] **Step 2: Run `go test ./internal/settings/` and see them fail**

- [ ] **Step 3: Implement `parseWatch(data []byte, md toml.MetaData, raw toml.Primitive) ([]Folder, error)` in `folders.go`, and call it from `ParseGlobal`**

`globalFile.Watch` becomes `toml.Primitive`. Choose the form with `md.Type("watch")`: `"Array"` decodes into `[]string`, `"Hash"` into `map[string]folderFile`, `""` means no `watch`, and any other type is the `watch takes a list of folders or a table of folders` error. Decode with `md.PrimitiveDecode` before calling `unknownKeyError`, so entries count as decoded. Run decode errors through `parseError` as today. Expand and clean each path with `expandHome` and `filepath.Clean`, skip empty ones, and report a repeat as `parse global.toml: watch lists the folder <path> more than once`. Sort table entries by `Path`.

- [ ] **Step 4: Make `keyLine` find a key inside an inline table on the same line**

Today `keyLine` only looks at the text before the first `=`. Add a match for the name, bare or quoted, right after `{` or `,` and followed by optional spaces and `=`. Its first match on a line gives that line.

- [ ] **Step 5: Run `make test`; all pass**

- [ ] **Step 6: Commit**

### Task 3: Work out each catalog's settings

**Files:**

- Create: `internal/settings/resolve.go`
- Modify: `internal/settings/settings.go` (remove `Lists`)
- Modify: `internal/daemon/crawl.go` (`catalogGlobs` returns a `settings.Resolved`; `crawlCatalog` passes its patterns to `trees.Members`)
- Test: `internal/settings/resolve_test.go`, `internal/daemon/crawl_test.go`

**Interfaces:**

- Consumes: `trees.Pattern`, `trees.Patterns` (Task 1), `Folder`, `Global.Watch` (Task 2).
- Produces:
  - `type Resolved struct { KeyName, Model, Owner string; Include, Exclude []trees.Pattern }`. `Owner` is the innermost watched folder that contains the catalog, or `""` if none does.
  - `func Resolve(g Global, dir string, c Catalog) Resolved`: `dir` is the catalog's absolute folder. The levels are built-in, top level, each folder in `g.Watch` that contains `dir` from outermost to innermost, then `c`. `KeyName` and `Model` come from the innermost level that sets them, falling back to `DefaultKeyName` and `claude-haiku-5-5`. Built-in, top-level, and catalog patterns get `Prefix ""`. A folder's patterns get `Prefix` set to the slash path from the folder to `dir`.
  - `func Containing(g Global, dir string) []Folder`: the folders whose `Path` contains `dir` (by path component, as `isWithin` in `cmd/catalog/init.go` checks), outermost first. Move `isWithin` into settings as `IsWithin(folder, root string) bool` and use it from `init.go`.

- [ ] **Step 1: Write the failing tests**

In `resolve_test.go`, with the spec's example `global.toml`:

- `TestResolveNestedFolderOverridesKey`: `/s/acme/venture/site` gives `KeyName` `venture`, `Model` `claude-haiku-5-5`, `Owner` `/s/acme/venture`.
- `TestResolveTopLevelKey`: `/s/acme/website` gives `KeyName` `acme` and `Owner` `/s/acme`.
- `TestResolveDefaults`: an empty `Global` gives `KeyName` `default` and `Model` `claude-haiku-5-5`.
- `TestResolveListsAddUp`: `Exclude` holds the built-in excludes, the top level's, each containing folder's, and the catalog's, in that order.
- `TestResolveFolderPatternPrefix`: with `"/n" = { exclude = ["journal/private/**"] }`, `Resolve(g, "/n/journal", Catalog{})` gives that pattern with `Prefix` `journal`, and a top-level exclude with `Prefix ""`.
- `TestResolveNoContainingFolder`: a `dir` outside every folder gives `Owner ""` and the top-level settings.
- `TestContainingIgnoresSiblingPrefix`: a folder `/s/a` doesn't contain `/s/ab`.

In `crawl_test.go`:

- `TestCrawlFolderExcludeMatchesFromWatchedFolder`: a watched folder `notes` with `exclude = ["journal/private/**"]`, a catalog at `notes/journal` holding `private/a.md` and `b.md`. After a crawl, the catalog lists `b.md` and not `private/a.md`.
- `TestCrawlCatalogIncludeCantUndoFolderExclude`: the folder excludes `**/secret.md`, and the catalog's config includes `secret.md`. `secret.md` stays out.

- [ ] **Step 2: Run `go test ./internal/settings/ ./internal/daemon/` and see them fail**

- [ ] **Step 3: Implement `Resolve`, `Containing`, and `IsWithin`, and switch `catalogGlobs` to `Resolve`. Rename it `catalogSettings`, keeping its last-good behavior.**

- [ ] **Step 4: Run `make test`; all pass**

- [ ] **Step 5: Commit**

### Task 4: Crawl each catalog once and use its own recipe

**Files:**

- Modify: `internal/daemon/daemon.go` (add `catalogs map[string]settings.Resolved`; replace `recipe()` with `recipeFor(dir string) model.Recipe`)
- Modify: `internal/daemon/crawl.go` (skip a catalog already crawled this crawl; record its `Resolved`), `internal/daemon/work.go` (`candidate`, `recipeFor`, `PartialRecipe`), `internal/daemon/catalog.go` (`summary` and `summaries` take `dir`), `internal/daemon/snapshot.go` (`summaryState` takes `dir`)
- Test: `internal/daemon/crawl_test.go`, `internal/daemon/update_test.go`, `internal/daemon/snapshot_test.go`

**Interfaces:**

- Consumes: `settings.Resolve`, `Resolved` (Task 3).
- Produces:
  - `func (d *Daemon) settingsFor(dir string) settings.Resolved`: the `Resolved` the last crawl recorded for the catalog in `dir`.
  - `func (d *Daemon) recipeFor(dir string) model.Recipe`: `profiler.Recipe(d.settingsFor(dir).Model)`.
  - Rename the existing `recipeFor(cs, c)` in `work.go` to `storeRecipe(cs []planner.Candidate, c planner.Candidate) model.Recipe`.

- [ ] **Step 1: Write the failing tests**

- `TestCrawlNestedWatchedFoldersCrawlCatalogOnce` (`crawl_test.go`): watched folders `root` and `root/inner`, one catalog at `root/inner/c`. After a crawl, `d.crawled` holds that catalog once, and the Store has one file list for it.
- `TestModelChangeInOneFolderUpdatesOnlyItsCatalogs` (`update_test.go`): two watched folders `a` and `b`, each with one summarized catalog. Change `b`'s entry to `model = "other-model"` and crawl again. Status counts `b`'s file as `to update`, `a`'s as summarized and not to update, and the next work step summarizes only `b`'s file under the recipe for `other-model`.
- `TestCatalogWithoutOwnFolderModelUsesTopLevel` (`snapshot_test.go`): a top-level `model` change still marks every catalog's files to update when no folder sets `model`. This pins today's behavior.

- [ ] **Step 2: Run `go test ./internal/daemon/` and see them fail**

- [ ] **Step 3: Implement as the Interfaces say. Keep a per-crawl `seen map[string]bool` in `Crawl`, since `Resolve` works from the catalog's folder and not from the watched folder that found it.**

- [ ] **Step 4: Run `make test`; all pass**

- [ ] **Step 5: Commit**

### Task 5: Keys in use and a client for each key and model

**Files:**

- Modify: `internal/settings/resolve.go` (add `KeysInUse`, `FoldersAsking`)
- Modify: `internal/daemon/daemon.go` (replace `Provider` and `apiKey` with `keys` and `clients`), `internal/daemon/global.go` (`reloadGlobal`, `reloadKey`, `useProvider`), `internal/daemon/work.go` (`Work` skips files without a client; `summarize` uses the file's client)
- Test: `internal/settings/resolve_test.go`, `internal/daemon/run_test.go`, `internal/daemon/helpers_test.go` (`newDaemon` sets keys and `NewProvider` instead of `Provider`)

**Interfaces:**

- Consumes: `Resolve`, `Containing` (Task 3); `settingsFor` (Task 4).
- Produces:
  - `func KeysInUse(g Global) []string`: the sorted, distinct key names that the folders in `g.Watch` resolve to for their own paths. It's empty when `g.Watch` is empty.
  - `func FoldersAsking(g Global, name string) (folders []string, topLevel bool)`: the folders whose own `key` is `name`, sorted, and whether a folder takes `name` from the top level.
  - `type clientKey struct{ keyName, model string }`
  - `type client struct { provider models.Provider; apiKey string; serviceFailures int; pausedUntil time.Time; pauseReason string; rejected map[fileKey]bool }`. Task 6 moves the pause fields in; in this task, add only `provider` and `apiKey`.
  - `func (d *Daemon) clientFor(dir string) *client`: the client for the catalog's `(KeyName, Model)`, built with `d.NewProvider` on first use, or nil when `d.keys` has no key under that name.
  - `func (d *Daemon) UseKeys(keys settings.Keys)`: keeps the keys in `KeysInUse(d.Global)`, drops clients whose key name left use or whose key's value changed, and ends their pauses.
  - `errNoKey` becomes a function `noKeyError(g settings.Global, name string) error`. It says `no key under the name global.toml asks for` when `topLevel` is true and no folder sets the name itself, and `no key under the name the watched folder <f> asks for` (or `the watched folders <f1>, <f2> ask for`) otherwise. It never includes `name`. When several names are missing, join the errors into one config error for `keys.toml`.

- [ ] **Step 1: Write the failing tests**

- `TestKeysInUse` (`resolve_test.go`): the spec's example gives `["acme", "personal", "venture"]`; an empty `Watch` gives none; a top-level `key` no folder inherits isn't in the list.
- `TestRunUsesEachFoldersKey` (`run_test.go`): watched folders `a` with `key = "one"` and `b` with `key = "two"`, and a `keys.toml` with both. After a run step, `NewProvider` was called with each key's value, and each catalog's file was summarized by the provider built for its own key.
- `TestRunMissingKeyStopsOnlyItsFolder`: `b` asks for `two`, which `keys.toml` lacks. `a`'s file gets summarized, `b`'s doesn't, and `ConfigErrors` has one entry for `keys.toml` that contains `b`'s path and doesn't contain `two`.
- `TestRunMissingKeyForFolderNotCreatedYet`: a watched folder that doesn't exist asks for a missing key. The config error names that folder, and the other folders' catalogs are summarized.
- `TestRunMovesFolderToNewKey`: after a summary under key `one`, edit `global.toml` so `a` uses `two`. The next step builds a provider for `two` and uses it for `a`.
- `TestRunPastedKeyNameNeverShown`: a folder entry with `key = "sk-ant-example"` and no such key in `keys.toml`. Neither the config errors, nor any journal event, nor `control.Format` of the snapshot contains `sk-ant-example`.
- `TestRunUnusedKeyNotKept`: `keys.toml` holds `spare`, which no folder uses. `d.keys` has no `spare`.
- Update `TestRunUsesKeyNamedInGlobal`, `TestRunMissingKeyNameIsConfigError`, and `TestRunKeepsLastKeyWhileKeysIsBroken` for the new fields, keeping what each pins.

- [ ] **Step 2: Run `go test ./internal/settings/ ./internal/daemon/` and see them fail**

- [ ] **Step 3: Implement as the Interfaces say**

`reloadGlobal` reads `keys.toml`, then calls `UseKeys`. The world-accessible rule drops every key and client. `Work` passes over a planned file whose `clientFor` is nil. `readyToSummarize` is true when at least one crawled catalog has a client.

- [ ] **Step 4: Run `make test`; all pass**

- [ ] **Step 5: Commit**

### Task 6: A pause for each client, in status and the journal

**Files:**

- Modify: `internal/daemon/daemon.go` (move `serviceFailures`, `pausedUntil`, `pauseReason`, and `rejected` into `client`), `internal/daemon/run.go` (`readyToSummarize`, `summarizeNext`, `pause`, `resume`), `internal/daemon/work.go` (`serviceError` carries its `clientKey`; `suspectService` counts per client), `internal/daemon/snapshot.go`
- Modify: `internal/control/control.go` (replace `PausedUntil` and `PauseReason` with `Pauses []Pause`), `internal/control/format.go` (`pauseLine`)
- Test: `internal/daemon/run_test.go`, `internal/daemon/snapshot_test.go`, `internal/control/format_test.go`

**Interfaces:**

- Consumes: `client`, `clientFor`, `Resolved.Owner` (Tasks 3 and 5).
- Produces:
  - `type Pause struct { Folder string; Until time.Time; Reason string }`: one for each watched folder whose catalogs the daemon isn't summarizing. A zero `Until` means it can't summarize until someone fixes a settings file.
  - `type serviceError struct { err error; client clientKey }`
  - `func (d *Daemon) foldersServedBy(k clientKey) []string`: the sorted, distinct `Owner` values of the crawled catalogs that use `k`.
  - Format: `Summarizing paused until <when>: <folder>: <reason>` and `Not summarizing: <folder>: <reason>`, one line each, sorted by folder. The reason for a missing key stays `no API key loaded from keys.toml`.

- [ ] **Step 1: Write the failing tests**

- `TestRunPauseForOneKeyLeavesOthersSummarizing` (`run_test.go`): folder `a`'s provider returns a 529 and folder `b`'s works. In one step, `b`'s file is summarized and `a`'s client is paused.
- `TestRunPauseAndResumeEventsNameFolders`: after `a`'s client fails once and then succeeds, the journal has one `pause` and one `resume` event with `Dir` equal to `a`'s path, and none for `b`.
- `TestRunRejectionsCountPerClient`: model rejections of files in `a` don't add to `b`'s count toward `rejectionsInARow`.
- `TestStatusPauseLinePerFolder` (`snapshot_test.go`): with `a` paused and `b` missing its key, `Pauses` holds `a` with a non-zero `Until` and `b` with a zero `Until` and `no API key loaded from keys.toml`.
- `TestFormatPauseLines` (`format_test.go`): the two `Pause` values give exactly `Summarizing paused until <when>: /s/a: overloaded\n` and `Not summarizing: /s/b: no API key loaded from keys.toml\n`, in folder order.
- Update `TestRunPausesOnServiceProblem` and `TestRunBacksOffWhileServiceKeepsFailing` to read the pause from `Pauses`.

- [ ] **Step 2: Run `go test ./internal/daemon/ ./internal/control/` and see them fail**

- [ ] **Step 3: Implement as the Interfaces say**

`pause` and `resume` act on the client from the `serviceError` and write one journal event for each folder in `foldersServedBy`. `step` goes on summarizing while any client with a waiting file isn't paused.

- [ ] **Step 4: Run `make test`; all pass**

- [ ] **Step 5: Commit**

### Task 7: The command line: status, setup, init, and `--once`

**Files:**

- Modify: `cmd/catalog/setup.go` (`settingsState`, `keysState`, `keyCheck`), `cmd/catalog/init.go` (`watchLine`), `cmd/catalog/main.go` (`runOnce`, `loadSettings`)
- Modify: `internal/daemon/daemon.go` (add `Roots []string`), `internal/daemon/crawl.go` (`Crawl` crawls `Roots` when set), `internal/daemon/daemon.go` (`Once` checks keys after the crawl)
- Test: `cmd/catalog/setup_test.go`, `cmd/catalog/init_test.go`, `cmd/catalog/main_test.go`, `internal/daemon/daemon_test.go`

**Interfaces:**

- Consumes: `KeysInUse`, `FoldersAsking`, `noKeyError`, `UseKeys`, `IsWithin` (Tasks 3 and 5).
- Produces:
  - `Daemon.Roots []string`: if set, `Crawl` crawls only these folders, and `Resolve` still uses every folder in `Global.Watch`.
  - `keysState(stateDir string, names []string) install.Keys`: `HasKey` is true when `keys.toml` has every name. `settingsState` and `keyCheck` pass `KeysInUse(g)`, or `[]string{g.KeyName()}` when it's empty, so a fresh setup with no folders still checks the top-level key as today. `keyCheck` returns `DefaultKeyMissing` when the first missing name is `default`, and `NamedKeyMissing` otherwise.
  - `loadSettings(stateDir string) (settings.Global, settings.Keys, error)`: no longer fails on a missing key.
  - `runOnce`: if no folder in `g.Watch` has `Path` equal to the absolute folder, it appends `settings.Folder{Path: abs}`. It sets `d.Roots = []string{abs}`, `d.NewProvider = models.NewAnthropic`, and calls `d.UseKeys(keys)`.
  - `Once`: after `Crawl`, if a crawled catalog's `clientFor` is nil, it returns `noKeyError` for that catalog's key name before summarizing anything.

- [ ] **Step 1: Write the failing tests**

- `TestStatusKeysLineEveryKeyInUse` (`setup_test.go`): two folders with keys `one` and `two`. With both in `keys.toml`, the line ends `(key set)`; with only `one`, it ends `(no key)`. Neither output contains `two`.
- `TestStatusKeysLineNoFolders`: `global.toml` with no `watch` and a `keys.toml` with `default` gives `(key set)`, as today.
- `TestKeyCheckFirstMissingName`: missing `default` gives `DefaultKeyMissing`, and missing only `two` gives `NamedKeyMissing`.
- `TestInitWatchLineTableForm` (`init_test.go`): a folder inside a table-form entry gets `The daemon watches this folder.`
- `TestOnceUsesWatchedFolderSettings` (`daemon_test.go`): `Global.Watch` holds `/s/a` with `key = "one"`, `Roots` is `/s/a/c`, and `keys.toml` has `one`. The run summarizes with `one`'s provider.
- `TestOnceStopsOnMissingKeyBeforeSummarizing`: the catalog needs a key `keys.toml` lacks. `Once` returns an error naming the watched folder and not the key's name, and the provider got no calls.
- `TestOnceStopsAtFirstServiceProblem`: two catalogs on different keys, and the first one summarized fails with a 529. `Once` returns that error, and the other catalog's file isn't summarized.

- [ ] **Step 2: Run `go test ./cmd/catalog/ ./internal/daemon/` and see them fail**

- [ ] **Step 3: Implement as the Interfaces say**

- [ ] **Step 4: Run `make test` and `make lint`; all pass**

- [ ] **Step 5: Commit**

### Task 8: Documentation

**Files:**

- Modify: `docs/reference/configuration.md`, `docs/reference/commands.md`, `docs/reference/files.md`, `docs/explanation/architecture.md`, `docs/explanation/catalogs.md` (only if its line about picking folders in `global.toml` no longer holds)
- Create: `docs/how-to/use-a-key-or-model-for-some-folders.md`, linked from `docs/README.md`'s how-to section and from `install-and-run.md` where it says how to change the key

What each doc says comes from the spec's "How it works" and "Docs to change". Load `operations:markdown` and `operations:diataxis` first, and follow `writing-style.md`. Keep reasons out of the reference docs and put them in `architecture.md`'s Settings section: why `key` and `model` go on the watched folder and not a catalog's config, and why `watch` has no table headers. Show only the list form and the multi-line inline table, never `[watch]` headers. The how-to walks through the personal-and-work case with made-up folders and key names, adding a key to `keys.toml`, then an entry to `watch`, and checking `catalog status`.

- [ ] **Step 1: Edit and create the docs**

- [ ] **Step 2: Run `make markdown`; it reports 0 issues**

- [ ] **Step 3: Reread each changed doc twice, once as a reader new to catalog and once as a critic, and fix what either would stumble on**

- [ ] **Step 4: Commit**

### Task 9: Finish the branch

- [ ] **Step 1: Run `make mutate PKG=./internal/settings`, then `./internal/trees`, `./internal/daemon`, and `./internal/control`. Add a test for each surviving mutant in the new or changed code, or write down in the ledger why it can't be killed.**

- [ ] **Step 2: Run `make test`, `make lint`, and `make markdown`; all pass**

- [ ] **Step 3: Run the whole-branch review and Claude Code's `/security-review`, as CLAUDE.md asks, and fix what they find**

- [ ] **Step 4: File issues for undone steps and deferred findings, delete this plan, and commit**
