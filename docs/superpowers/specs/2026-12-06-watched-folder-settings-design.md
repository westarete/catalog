# Settings for each watched folder: design

A person can give each folder they list in `watch` its own `key`, `model`, `include`, and `exclude`, under the same names `global.toml` uses at its top level. Those settings apply to every catalog inside the folder, and a watched folder listed inside another overrides the settings of the one above it. The plain list of folders that `global.toml` holds today stays valid and keeps its meaning, so a person with one account changes nothing. A catalog's own `config.toml` still can't choose a key or a model.

## Why, and what success looks like

People keep work for different accounts on one Mac: their own projects beside their employer's, or one client's folders beside another's. Today the daemon summarizes every catalog with the one `key` and the one `model` that `global.toml` sets ([Configuration](../../reference/configuration.md#globaltoml)), so a person can't charge the summaries of their personal folders to a personal account. The other settings have the same need: a cheaper model for a large archive, a local model ([#24](https://github.com/westarete/catalog/issues/24)) for folders that shouldn't leave the Mac, or leaving the same files out of every catalog in one folder.

The [config files design](2026-11-22-config-files-design.md) left "a model and key per catalog" for later and kept settings off watched folders, because nothing was left to attach to one. Now something is. Which account pays, and which model service reads the files, is the person's choice for their own machine. A catalog's config can arrive with a clone, so the daemon trusts it less and doesn't let it set `model` or `key` ([architecture, Settings](../../explanation/architecture.md#settings)). The person already says which folders are theirs to catalog in `watch`, so that's where these choices go.

These are the cases the design has to handle, with made-up folders:

1. One person, one key, one folder such as `~/src`. This is most people, and it stays one line.
2. Personal and work folders, with a key for each.
3. An agency whose clients pay for their own work: a folder for each client, each with its own key, and sometimes two folders for one client.
4. An exception inside a folder: everything in `~/src/acme` uses the work key, except `~/src/acme/venture`, which a separate venture pays for.
5. One account across scattered folders, such as `~/src/personal` and `~/notes`.
6. A different model for one folder: a cheaper one for an archive, or later a local one for tax records.
7. Leaving the same files, such as drafts, out of every catalog in one folder.
8. Moving a repository from one folder to another. Its catalog should take the new folder's settings without an edit.
9. A repository shared with other people. Its config must never choose whose key pays.

It works when:

- Each case above takes at most one entry for each folder involved, and no setting is repeated except a key's name where two folders share a key.
- Every `global.toml` that loads in the current release loads unchanged and means the same thing.
- A problem with one key, such as a revoked key or a rate limit, stops only the catalogs that use that key.
- `catalog status` says which watched folder can't be summarized and why, without printing a key or a key's name.

## Goals

- One rule for every level: a watched folder takes the settings the top level of `global.toml` takes, under the same names.
- The simplest `global.toml` stays a list of folders.
- A catalog's settings follow where it sits.
- Each key's problems stay with the catalogs that use it.

## Non-goals

- Model services other than Anthropic, and local models ([#24](https://github.com/westarete/catalog/issues/24)). This design gives them a place to be chosen.
- A command that writes a watched folder's settings. That belongs with the command redesign ([#25](https://github.com/westarete/catalog/issues/25)).
- Letting a catalog's config choose a key by name, which the architecture describes as direction. This design doesn't build it and doesn't rule it out.
- Summarizing the same content again for each key. The Store keeps one summary for each content hash and recipe, as today, whichever catalog it was written for.
- Summarizing for two keys at the same time. The daemon still summarizes one file at a time.

## Anti-goals

- A key, a key's name, or the value of `key` in a status line, an error, or a journal entry.
- A setting that lands in a different watched folder than the person meant, without an error, in any layout our docs show.
- A `global.toml` that loads in the current release and fails or changes meaning after this one. The one exception is a folder listed twice, described under [watch](#watch).
- A revoked key, or a rate limit on one key, stopping catalogs that don't use that key.

## Constraints

- The TOML library is BurntSushi/toml v1.6.0. Its README says it's compatible with TOML v1.1.0, and its lexer (`lexInlineTableValue` and `lexInlineTableValueEnd` in `lex.go`) skips newlines and comments inside an inline table and accepts a comma before the closing `}`. TOML 1.0 requires an inline table to sit on one line.
- The daemon rereads `global.toml` and `keys.toml` on every crawl and keeps the last settings that loaded when a file fails ([Configuration](../../reference/configuration.md#when-a-file-doesnt-load)).
- The daemon summarizes one file at a time in a single loop ([architecture](../../explanation/architecture.md#how-work-moves)).
- The Store keys each summary by the file's content hash and a recipe, and the recipe includes the model's name (`profiler.Recipe`).
- The program is before 1.0, so a release may change the format ([Release catalog](../../how-to/release.md)).

## Approaches

### Where a watched folder's settings live

- **In each catalog's `config.toml`.** Everyone who shares a folder would share the choice of whose key pays, a config that arrived with a clone could move charges to a person's personal key, and a person with forty repositories in one folder would repeat the setting forty times.
- **In a separate table in `global.toml` that maps folders to settings.** It's a second list of folders beside `watch` that the person has to keep in step with it.
- **On the entries in `watch`.** Chosen. The person already lists their folders there, and a watched folder is the unit people think of as one account's work.

### How to write it in TOML

The structure is a map from folder to a few settings. TOML handles fixed names well and maps keyed by arbitrary strings awkwardly, so every layout costs something. The deciding risk is a line someone adds at the end of the file: TOML puts a line in the table whose header comes last above it, so in any layout with a header for each folder, `exclude = ["**/secrets/**"]` added at the bottom applies only to the last folder, and the daemon can't tell, because `exclude` is a setting a folder can hold.

- **A header for each folder** (`[watch."~/src/acme"]`). Each folder reads like a small config file, but it has the end-of-file problem.
- **Folders as top-level headers** (`["~/src/acme"]`). Shortest, with the same problem, and folders would share one namespace with any table we add later, such as settings for a local model service.
- **An array of tables** (`[[watch]]` with `folder = ...`), the 0.6 layout. Same problem, and the folder is no longer the entry's identity, so TOML can't catch a folder listed twice.
- **Dotted keys** (`watch."~/src/acme".key = "acme"`). No headers, but the folder is repeated for every setting.
- **One inline table keyed by folder, or a plain list of folders.** Chosen. The file has no table headers, so a line outside `watch` is a default for every folder wherever it sits, and a folder's settings sit inside its braces. The folder is each entry's identity. The list form keeps today's files valid and keeps the common case to one line.

Other formats were weighed too. YAML reads best for this shape, but indentation decides which folder a setting belongs to with no check, every glob we use starts with `*`, which YAML reads as an alias unless it's quoted, and its implicit typing makes a bare `~` null. HCL's labeled blocks fit the shape exactly, but few people outside infrastructure work have seen HCL. JSON has no comments. A catalog's `config.toml` uses the same names, so switching `global.toml` alone would split the levels across two formats.

### Which settings a watched folder takes

- **All four: `key`, `model`, `include`, and `exclude`.** Chosen. The rule that a folder takes what the top level takes is what keeps the design simple, and `include` and `exclude` cost one more level in an existing function.
- **`key` only, for now.** Smaller, but a folder would reject `model` and `exclude` until a later release, an exception people would have to learn and then unlearn.

### How the daemon handles watched folders

- **One daemon that works out each catalog's settings.** Chosen. The crawl records each catalog's settings from the watched folder it belongs to, and the daemon keeps a model client for each key and model in use, each with its own pause. Nesting, crawling each catalog once, and status stay in one place.
- **A separate crawl-and-summarize loop for each watched folder.** Most of today's code would be reused unchanged, but nested folders would need the loops to agree on which owns each catalog, status would merge several loops' state, and it pulls against the architecture's single loop that owns the Store and the journal.

Two others were set aside: a daemon process for each folder, with its own state folder, which needs [#7](https://github.com/westarete/catalog/issues/7) and can't handle nesting; and choosing the key for each request from the file's path, which is the chosen approach with the lookup spread through the code.

## How it works

### watch

`watch` in `global.toml` takes one of two forms. A list of folders, as today:

```toml
watch = ["~/src/acme", "~/src/personal"]
```

Or an inline table keyed by folder, where each value holds that folder's settings:

```toml
key = "acme"
model = "claude-haiku-5-5"

watch = {
  "~/src/acme" = {},
  "~/src/acme/venture" = { key = "venture" },
  "~/src/personal" = { key = "personal" },
  "~/notes" = {
    key = "personal",
    exclude = ["**/drafts/**"],
  },
}
```

- The daemon reads a list exactly as a table whose every value is `{}`. Everything after parsing works on the table.
- An entry can set `key`, `model`, `include`, and `exclude`, with the same types as at the top level. Any other name in an entry is an unknown key: the file fails to load, and the error gives the line and suggests the nearest known name, as [Unknown keys](../../reference/configuration.md#unknown-keys) describes.
- An entry's value must be a table. Anything else is a type error and the file fails to load. This also catches a setting added below a `[watch]` header, since `exclude = [...]` there would be an entry whose value is a list.
- `watch` of any other type, such as a single string, fails the file with an error saying that `watch` takes a list of folders or a table of folders.
- Folders follow today's rules ([watch](../../reference/configuration.md#watch)): `~` and `~/` expand to the home folder, a relative folder is skipped with a config error, and an empty string is skipped without one.
- Two entries that name the same folder once `~` is expanded and the path is cleaned, such as `~/src`, `~/src/`, and `/Users/alex/src`, fail the file. TOML already rejects two identical keys in a table; the daemon checks the rest, in both forms, so the two forms mean the same thing. The error gives the folder, since folders already appear in errors. A file that lists a folder twice loads today, with each copy crawled, so this is the one file that stops loading after this change. Before each crawl, the daemon replaces each watched folder that exists with its path on disk, following symbolic links and spelling each part as its parent folder lists it, so two entries that are one folder on disk also fail the file, and a catalog matches the watched folders that contain it whatever their case or links.
- An empty `key` or `model` in an entry means the entry doesn't set it.
- TOML has other layouts for the same table: a `[watch]` header followed by one line for each folder, or a `[watch."~/src/acme"]` header for each folder. They produce the same data, and the daemon accepts them: BurntSushi/toml's parser gives a table from a header and an inline table the same type (`tomlHash` in `parse.go`), and its `MetaData` offers no way to tell them apart. Our docs and examples show only the list and the inline table.

### How settings combine

A catalog's settings come from these levels, in order:

1. The built-in defaults: model `claude-haiku-5-5`, key `default`, and the built-in `include` and `exclude` lists.
2. The top level of `global.toml`.
3. Each watched folder that contains the catalog, from the outermost to the innermost.
4. The catalog's `.catalog/config.toml`.

- `include` and `exclude` add up across every level, as they do across three levels today ([How lists combine](../../reference/configuration.md#how-lists-combine)). Exclusion still wins, so neither a watched folder's `include` nor a catalog's can bring back a file that any level excludes.
- A pattern is relative to the folder its setting belongs to. A catalog's patterns are matched against each file's path from the catalog's folder, as today, and a watched folder's patterns against the file's path from that watched folder. The top level of `global.toml` belongs to no folder, so its patterns stay relative to each catalog's folder, as today. So `"~/notes" = { exclude = ["journal/private/**"] }` leaves out `~/notes/journal/private` whether the catalog is `~/notes` or `~/notes/journal`. Matching a pattern against the path from the catalog's folder instead would leave that folder in the second catalog, and the daemon would send it to the model service. A pattern that starts with `**/` matches the same files either way.
- `key` and `model` come from the innermost level that sets them. A catalog's config still can't set them.
- A catalog belongs to every watched folder that contains its folder, so in the example above a catalog at `~/src/acme/venture/site` takes `model` from the top level, `key` from `~/src/acme/venture`, and the lists from all four levels.
- The daemon crawls each catalog once per crawl, however many watched folders contain it.
- Settings apply to whole catalogs, not to single files. A watched folder inside a catalog's folder, such as `~/src/acme/website/docs` when `~/src/acme/website` is a catalog, applies only to catalogs inside it, so it doesn't change the files of the catalog above it.

With the example above:

| Catalog | key | model | Lists add |
| --- | --- | --- | --- |
| `~/src/acme/website` | `acme` (top level) | `claude-haiku-5-5` | built-in, top level, `~/src/acme`, catalog |
| `~/src/acme/venture/site` | `venture` | `claude-haiku-5-5` | built-in, top level, `~/src/acme`, `~/src/acme/venture`, catalog |
| `~/notes/journal` | `personal` | `claude-haiku-5-5` | built-in, top level, `~/notes` with `**/drafts/**`, catalog |

### Keys and model clients

- A key is in use when some watched folder asks for it, by its own `key` or by the one it takes from a level above. The settings alone decide this, not the catalogs a crawl finds, so `catalog status`, `catalog setup`, and the daemon agree without a crawl, and a folder with no catalog yet still reports a missing key. The daemon keeps in memory only the keys in use. A key no folder uses, including the top-level `key` when every watched folder sets its own, isn't kept, and its absence isn't an error.
- If `keys.toml` has no key under a name in use, the daemon doesn't summarize the catalogs that need it and goes on with the rest. Its config error names the watched folders that ask for the key, or `global.toml` when the top level asks, and never the name.
- The daemon keeps one model client for each pair of key and model in use. When a key's value or a pair's model changes, it builds a new client for that pair and ends that pair's pause, as it ends the single pause today.
- Each client has its own pause, its own backoff count, and its own count of the files the model rejected in a row, which today decides when rejections count as the service failing.
- The journal's `pause` and `resume` events, which have no `dir` today, get one event for each watched folder the client serves, with `dir` set to that folder. A reader can then match each `resume` to its `pause`, and no event needs a key's name.
- The Planner still orders every waiting file across all catalogs. The daemon summarizes the first one whose catalog has a client that isn't paused, and skips the others. A step goes on summarizing while any file has such a client.
- The world-accessible rules don't change: if `global.toml` or `keys.toml` is world-accessible, the daemon drops every key it loaded.

### Recipes

Each catalog's summaries use the recipe for that catalog's model, including the partial recipe for the second pass. A change to one watched folder's `model` makes the daemon update the summaries in that folder's catalogs only; today a change to `model` updates every summary on the Mac. `catalog status` counts a catalog's files `to update` against that catalog's recipe.

Two catalogs that hold a file with the same content and use the same model share one summary, as they do today. The daemon writes it once, under the key of whichever catalog it reached first.

### catalog daemon --once

`catalog daemon --once <folder>` uses, for each catalog it finds, the settings the running daemon would use: those of the watched folders in `global.toml` that contain the catalog, or the top level alone if none does. Before it summarizes anything, it stops with code 1 if a catalog it found needs a key that `keys.toml` doesn't have, naming the watched folder. As today, it stops at the first service problem and exits with code 1, whichever key the problem came from: the command is for trying one folder, where a failure should end the run.

### catalog status

- The `Keys:` line keeps its fixed texts and never names a key. It reads `(key set)` when `keys.toml` has every key in use, and `(no key)` when it lacks any of them. The config errors say which watched folders lack one.
- The pause lines become one line for each watched folder whose catalogs the daemon isn't summarizing. Each keeps today's start, `Summarizing paused until <time>:` or `Not summarizing:`, followed by the folder and today's reason, such as `no API key loaded from keys.toml`.
- The catalog lines don't change.

The `operations:catalog` skill in internal-skills tells an agent that setup is unfinished when it sees `(no key)` after `Keys:` or a line starting `Not summarizing:`. Keeping those texts keeps the skill working without a change to that repository.

### catalog setup and catalog init

`catalog setup` doesn't change: it still writes the list form and asks for one key, which it saves under the name `default`. `catalog init` still says whether a watched folder contains the folder, now checking every folder in either form.

## Sensitive data in this change

| Data | Where a copy ends up | Who can read it there |
| --- | --- | --- |
| API keys | `keys.toml` in the state folder, mode 0600, refused while world-accessible; the daemon's memory, now one copy for each key in use | The person's account. No status line, error, log, or journal entry gets a key. |
| Key names and models for each watched folder | `global.toml` in the state folder, refused while world-accessible | The person's account. Errors and status lines name the watched folder, never the key's name. |
| Watched folders | `global.toml`; status and the journal, as paths in errors and pause lines | The person's account, as today |
| The files a catalog covers, sent for summaries | The model service, under the account that owns the key the catalog's watched folder chooses | That account at the model service. Today every catalog's files go under one account. |
| Summaries | The Store in the state folder, mode 0700, shared across catalogs by content and recipe | The person's account, as today |
| Names in the folders above each watched folder | The memory of the daemon, on every crawl, and of `catalog init` and `catalog daemon --once`, while they run | The person's account. Nothing writes them to a file, the log, or the journal. |

What changes for privacy and security:

- A person can send each folder's files under the account they belong to, so personal files stay out of a work account's requests and the reverse. Later, a folder's `model` can keep its files on the Mac.
- A watched folder's `exclude` leaves files out of every catalog in that folder with one line.
- A catalog's config still can't choose a key or a model, so a repository from someone else can't move charges to a person's personal key or send their files to another service.
- Whoever can change `global.toml` decides which account pays for which folder, as they already decide which files go to the model service. The daemon still refuses the file while it's world-accessible.
- The daemon keeps only the keys in use. Reading `keys.toml` still passes every key in it through memory for a moment on each reread, as today, but a key a person keeps there for later isn't held after the reread. While `global.toml` fails, it keeps the keys the last `global.toml` that loaded used, including any whose only entry is now a duplicate on disk, since it doesn't reread `keys.toml` until the file loads.
- A setting in the wrong place in the layouts our docs show fails the file instead of applying to the wrong folder. The per-folder header layout, which our docs don't show, still has the end-of-file problem.
- To spell each watched folder as it is on disk, the daemon lists the folders above it on every crawl, and so do `catalog init` and `catalog daemon --once` when they run. It reads the names each folder lists and, when the name as written isn't among them, the file IDs of the entries (`lstat`) to find the one that matches. It keeps them in memory only and logs none of them; only the watched folder's own path reaches status and the journal, as before, though now spelled as it is on disk instead of as written. If it can't list one of those folders, it keeps the path with its links resolved and each part as written.
- No new file, socket, or permission.

## Quality, size, and cost

Quality and size don't change: each catalog's files, prompts, and entries are the same as today. The number of model calls doesn't change either. Each call is charged to the account the catalog's watched folder chooses, and a cheaper model for one folder can lower cost. A model change in one folder updates only that folder's summaries, where today it updates every summary on the Mac.

## Docs to change

- [Configuration](../../reference/configuration.md): the two forms of `watch`, the settings an entry takes, the levels and how single values combine (rename "How lists combine" to "How settings combine"), what each level's patterns are relative to, the new errors, and which keys the daemon loads.
- [Commands](../../reference/commands.md): the `Keys:` line, the pause lines, and `catalog daemon --once`.
- [Files](../../reference/files.md): `dir` on the journal's `pause` and `resume` events.
- [Architecture](../../explanation/architecture.md): in Settings, the watched folder as a level and why `key` and `model` attach to it; in the Daemon and Models sections, a client and a pause for each key and model.
- A new how-to in `docs/how-to/`, such as "Use a different key or model for some folders", for the person with a goal in scenarios 2 to 7.
- [Where catalogs go](../../explanation/catalogs.md), where it says a person picks folders and settings in `global.toml`, if the new level changes what it says.

The project has no tutorials, and this change doesn't need one.

## How we'll know it works

- Tests cover each rule above, including: a list and the equivalent table giving the same settings; an unknown name in an entry reported by line; a non-table entry, and a setting below a `[watch]` header, failing the file; `~/src`, `~/src/`, and the expanded path counted as one folder; a nested folder overriding `key` and `model` while lists add; a folder's `exclude` that a catalog's `include` can't undo; a watched folder's pattern without `**/` matching from the watched folder in a catalog below it, while a top-level pattern still matches from the catalog; a catalog inside two watched folders crawled once; a missing key stopping only the catalogs that need it; a pause for one client leaving another summarizing; a model change in one folder marking only its catalogs' files to update; no status line, error, or journal entry naming a key; and every `global.toml` from the current tests loading with the same meaning.
- Mutation testing with Gremlins over the new and changed code, as CLAUDE.md asks.
- After release, the developer's `global.toml` with a key for each of two folders, and `catalog status` showing both summarizing with no config errors.

## Left to the builder

- How to find the line of an error in an entry, and of a folder listed twice under two spellings.
- The exact wording of the new errors, the `Keys:` text for a missing key, and the pause lines, within the rules above.
- How the crawl avoids crawling a catalog twice when watched folders nest.
- How the daemon holds each catalog's settings and its clients.
