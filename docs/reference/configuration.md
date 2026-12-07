# Configuration

The daemon reads three settings files: `keys.toml` and `global.toml` in the state folder, which apply to every catalog on the Mac, and `.catalog/config.toml` in each catalog, which also marks its folder as a catalog. This page lists where each file lives, every key the daemon reads, its type and default, how the settings from each level combine, and how soon edits take effect. For why the settings are split this way, see the [architecture's Settings section](../explanation/architecture.md#settings); for why catalogs go where they do, see [where catalogs go](../explanation/catalogs.md); for the commands that write and read these files, see [commands](commands.md).

All three files are in [TOML](https://toml.io/). The daemon rejects a file that holds a key it doesn't read, as [Unknown keys](#unknown-keys) describes.

## The state folder

The daemon keeps `keys.toml`, `global.toml`, and its own state in one folder:

```text
~/Library/Application Support/com.westarete.catalog
```

The program takes the home folder from `$HOME`. `catalog daemon`, `catalog daemon --once`, and `catalog setup` create the folder with mode 0700 and set that mode if it already exists.

## keys.toml

The file is `keys.toml` in the state folder. It holds API keys by name, each a string at the top level of the file. Any name works:

```toml
default = "sk-example-not-a-real-key"
acme = "sk-example-another-made-up-key"
```

Each catalog uses the key that `key` names in `global.toml`, at the top level or in the entry of a watched folder that contains the catalog, as [How settings combine](#how-settings-combine) describes, or the one named `default` when no level sets `key`. A key is in use when the daemon would summarize the catalogs in a watched folder with it, because the folder's entry sets it as `key` or the folder takes it from a level above. The daemon keeps in memory only the keys in use, and a key no watched folder uses can be missing without an error. While `global.toml` fails to load, the daemon goes on holding the keys the last `global.toml` that loaded used, including any whose only entry is now a duplicate on disk. It reads an API key only from this file, never from `global.toml`, a catalog's config, the `ANTHROPIC_API_KEY` environment variable, or any other environment variable.

[`catalog setup`](commands.md#catalog-setup) creates the file with mode 0600 whenever it's missing. If the person gave a key, the file holds it under the name `default`; if they skipped it, the file holds only this comment:

```toml
# Your Anthropic API keys, one per line, by name. The daemon uses
# the one named default unless global.toml names another with key.
# default = "your-key"
```

A key added to that file by hand is then in a file only its owner can read. A person can also write `keys.toml` without setup. If you do, restrict it with `chmod 600`, because the daemon won't use it while it is world-accessible, meaning any of its world read, write, or execute bits is set. Group read and write are allowed, so you can share the file with a group on purpose. The daemon never changes the file or its mode.

Every value must be a string. A value of another type makes the file fail to load with `parse keys.toml: line <n>: a key's value isn't a string`; text that isn't TOML gives `parse keys.toml: line <n>: not valid TOML`. Neither error names a key or quotes a value, since a person may have pasted a key where its name belongs.

### Without a key

When `keys.toml` lacks a key in use, the daemon still crawls and writes the listing of every catalog, but it summarizes nothing in the catalogs that use that key, and goes on summarizing the others. `catalog status` shows `Not summarizing: <folder>: no API key loaded from keys.toml` for each watched folder whose catalogs use it. It also shows one of these `Config error` lines, where `<path>` is the path of `keys.toml`:

- `Config error: <path>: not found; run catalog setup` when the file is missing.
- `Config error: <path>: no key under the name <who> asks for` when the file has no key by a name in use, or an empty one.

In the second message, `<who>` says where the missing key's name comes from:

- `global.toml`, when the watched folders take the key from the top level of `global.toml`, or from the default.
- `the watched folder <folder>`, or `the watched folders <folder>, <folder>` with `ask` in place of `asks`, when the folders set `key` themselves.
- `global.toml and the watched folder <folder>`, with `ask`, when both do.

When several keys are missing, the line gives one message for each, separated by `; `. No message names a missing key, since a person could paste anything into `key`. [`catalog daemon --once`](commands.md#catalog-daemon---once) stops before it summarizes anything if a catalog it finds uses a missing key.

When you change the value of a key, or move a watched folder to another key or model, the daemon starts using the new one for the catalogs it applies to, and ends any pause that was waiting out a problem with the old one.

## global.toml

The file is `global.toml` in the state folder. It holds the folders to watch, this machine's choice of model and key, and the `include` and `exclude` lists, both for every catalog and for the catalogs in each watched folder. It holds no secret. [`catalog setup`](commands.md#catalog-setup) creates it with mode 0600 if it's missing, holding only a `watch` list, and a person can write it instead. The daemon never changes it or its mode, but it won't use the file while it is world-accessible, with the same rule as `keys.toml`, because whoever can change the file decides which of the person's files go to the model service.

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `watch` | array of strings, or table of tables | none | The folders to crawl for catalogs, each with its own settings in the table form, as [watch](#watch) describes. |
| `model` | string | `claude-haiku-5-5` | The model that writes summaries, unless a watched folder sets its own. An empty string gives the default. |
| `key` | string | `default` | The name of the key in `keys.toml` that the daemon sends to the model service, unless a watched folder sets its own. |
| `include` | array of strings | none | Patterns for more files to catalog, added to the built-in list for every catalog. |
| `exclude` | array of strings | none | Patterns for files to leave out of every catalog, added to the built-in list. Exclusion wins. |

An example, with made-up folders:

```toml
watch = [
  "~/src/acme/website",
  "/Users/alex/notes",
]

model = "claude-haiku-5-5"
key = "default"
include = ["**/*.go"]
exclude = ["**/drafts/**"]
```

### watch

The daemon crawls each folder in `watch` for catalogs. With no `watch`, or an empty one, it crawls nothing. `watch` takes one of two forms. The first is a list of folders:

```toml
watch = ["~/src/acme", "~/src/personal"]
```

The second is an inline table keyed by folder, where each folder's value is a table of its settings, or `{}` for none:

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

The daemon reads TOML 1.1, which lets an inline table span several lines, hold comments, and end with a comma before the closing `}`. TOML 1.0 requires an inline table to sit on one line.

- The daemon reads a list as a table in which every folder's value is `{}`.
- A folder's entry can set `key`, `model`, `include`, and `exclude`, with the same types as at the top level. [How settings combine](#how-settings-combine) says how they combine with the other levels. An empty `key` or `model` in an entry means the entry doesn't set it.
- Any other name in an entry is an [unknown key](#unknown-keys), and the file fails to load.
- Each folder's value must be a table. Any other value makes the file fail to load with `a value has the wrong type`, and the line.
- A table under the name of a setting, such as `model = {}` written below a `[watch]` header when it was meant for the top of the file, makes the file fail to load with `parse global.toml: line <n>: model is a setting, not a folder; move it above watch`. The names that count are `key`, `model`, `include`, `exclude`, and `watch`. Without this check, the daemon would read the table as a relative folder called `model`.
- A `watch` of any other type, such as a single string, makes the file fail to load with `parse global.toml: watch takes a list of folders or a table of folders`.
- A folder that is `~`, or starts with `~/`, has that part replaced with the home folder. A path starting with `~` and a user name, such as `~other/x`, isn't expanded.
- A folder must be an absolute path after that. A relative one is skipped, and `catalog status` shows a `Config error` for it: `watch folder must be an absolute path or start with ~/; skipped`. An empty string is skipped without an error.
- The daemon matches each watched folder by the folder on disk. For a folder that exists, it follows every symbolic link in the path, so a link and the folder it points to are one watched folder. It also spells each part of the path as its parent folder lists it, so on a file system that ignores case, it takes `~/Clients/acme` as `~/Clients/Acme` when that's how `~/Clients` lists the folder. To do that it lists each folder above the watched folder; if it can't list one, it still follows the links but keeps each part's case as written, so there `~/Clients/acme` and `~/Clients/Acme` are different watched folders. It crawls the folder at the path it found, so `catalog status` and the journal give the paths of its catalogs spelled that way. It matches a folder that doesn't exist yet as written, and looks for it on disk again at each crawl.
- A folder listed twice makes the file fail to load, even under two spellings of one folder on disk, such as `~/src`, `~/src/`, and `/Users/alex/src`, or a symbolic link and the folder it points to. When the two entries are the same path once `~` is expanded and the path cleaned, as `~/src/` and `~/src/./` both become `~/src`, the error gives that path; when only the disk shows them to be one folder, it gives the folder as it is on disk. Either way it looks like `parse global.toml: watch lists the folder /Users/alex/src more than once`.
- Two entries can also become one folder after the file last loaded, as when a folder that didn't exist becomes a symbolic link to another watched folder. The file then fails to load with the error above, and the daemon goes on with the settings that loaded last, as [When a file doesn't load](#when-a-file-doesnt-load) describes. It crawls that folder once, with the settings of the entry that comes first: the earlier one in a list, or the one whose path, with `~` expanded, sorts first in a table. The other entry's `key`, `model`, `include`, and `exclude` don't apply until you fix the file. If the file fails for another reason at the same time, its `Config error` line gives both errors, separated by `; `, and the journal records the duplicate as a config error of its own the first time it appears, even if it recorded the other error earlier.
- A watched folder can sit inside another. The daemon crawls each catalog once per crawl, however many watched folders contain it.

### key

`key` names the entry in `keys.toml` to use, at the top level or in a watched folder's entry. At the top level, an empty string, or no `key` at all, means `default`. `catalog status` and the daemon's errors never print the value of `key`, since a person could paste the API key itself there by mistake.

## .catalog/config.toml

A folder inside a watched folder is a catalog when its `.catalog/` folder holds a regular file named `config.toml`. The file can be empty or hold only comments. A symbolic link or a folder named `config.toml` doesn't count, and neither does a `.catalog/` folder the daemon can't list. A `.catalog/` folder without a `config.toml` isn't a catalog: the daemon stops updating any `catalog.md` left in it and doesn't delete it. [`catalog init`](commands.md#catalog-init) writes a `config.toml` that sets nothing and explains each setting in comments; a person can also create the file.

The daemon reads two keys from it:

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `include` | array of strings | none | Patterns for more files this catalog covers, added to the lists from `global.toml` and the built-in lists. |
| `exclude` | array of strings | none | Patterns for files this catalog leaves out, added to the lists from `global.toml` and the built-in lists. |

```toml
include = ["**/*.go"]
exclude = ["notes/private/**"]
```

The patterns are relative to this catalog's folder, the one that holds `.catalog/`. A catalog's config can't set `watch`, `model`, or `key`, and the daemon rejects one that holds any of them, or an API key pasted as a key's name, as an [unknown key](#unknown-keys). It holds no secret, so it can be shared, copied, or committed with the folder.

A catalog's `include` can cover more of its folder than the global lists do, so a config that arrives with a clone decides which more of that folder's files the daemon summarizes and sends to the person's model service. It can't bring back a file the person excluded in `global.toml`. [Profiles](../explanation/profiles.md) explains what the model service receives.

## How settings combine

A catalog's settings come from these levels, from the outermost to the innermost:

1. The built-in defaults: model `claude-haiku-5-5`, key `default`, and the built-in lists, which include `**/*.csv`, `**/*.md`, `**/*.pdf`, and `**/*.txt` and exclude `**/CLAUDE.md` and `**/AGENTS.md`.
2. The top level of `global.toml`.
3. The entry of each watched folder that contains the catalog's folder, from the outermost to the innermost.
4. The catalog's `.catalog/config.toml`, which sets only `include` and `exclude`.

`key` and `model` come from the innermost level that sets them.

`include` and `exclude` add up: each level adds to the levels before it, and none replaces them. A file belongs to a catalog if it matches any `include` pattern and no `exclude` pattern, from any level. There are no `!` patterns, and the order of patterns doesn't matter.

So a catalog can leave out one more file, or cover one more type of file, with one line, and no setting can bring back a file that an `exclude` at any level leaves out. If `global.toml` has `exclude = ["secrets.txt"]` and a catalog's config has `include = ["secrets.txt"]`, the catalog leaves `secrets.txt` out. No setting can include `CLAUDE.md` or `AGENTS.md`.

A catalog belongs to every watched folder that contains its folder. With the `global.toml` in [watch](#watch), these catalogs get these settings:

| Catalog | `key` | `model` | Lists from |
| --- | --- | --- | --- |
| `~/src/acme/website` | `acme`, from the top level | `claude-haiku-5-5` | built-in, top level, `~/src/acme`, the catalog |
| `~/src/acme/venture/site` | `venture` | `claude-haiku-5-5` | built-in, top level, `~/src/acme`, `~/src/acme/venture`, the catalog |
| `~/notes/journal` | `personal` | `claude-haiku-5-5` | built-in, top level, `~/notes`, the catalog |

Settings apply to whole catalogs. A watched folder inside a catalog's folder, such as `~/src/acme/website/docs` when `~/src/acme/website` is a catalog, applies only to catalogs inside it, and doesn't change which files the catalog above it covers.

`README.md` is in the built-in `include` list through `**/*.md`. To leave a catalog's README out, add `exclude = ["README.md"]` to its config, `exclude = ["**/README.md"]` to a watched folder's entry for every README in that folder, or the same to the top level of `global.toml` for every README everywhere. To leave out a type of file the built-in list includes, exclude it the same way, for example `exclude = ["**/*.csv"]`.

These rules apply to the matching:

- Each pattern is matched against a file's path, written with `/` separators, from the folder its setting belongs to. A catalog's patterns match from the catalog's folder, and a watched folder's patterns match from that watched folder. The built-in patterns and those at the top level of `global.toml` belong to no folder, so they match from each catalog's folder. So `"~/notes" = { exclude = ["journal/private/**"] }` leaves out `~/notes/journal/private` whether the catalog is `~/notes` or `~/notes/journal`. A pattern that starts with `**/` matches the same files from any of those folders.
- `*` and `?` match within one path segment, as in Go's `path.Match`, which also reads `[...]` as a character class. A `**` segment matches zero or more segments.
- Only regular files match. The daemon never follows a symbolic link to a file.
- Whatever the patterns say, a catalog never includes anything under a `.git` folder, anything under a `.catalog` folder, or anything under a subfolder with a `.catalog` folder of its own. That subfolder needn't be a catalog: the catalog above leaves out a subfolder whose `.catalog` folder has no `config.toml`, though the daemon doesn't catalog that subfolder either. A `.catalog` that is a symbolic link or a file doesn't count.

## Unknown keys

A key the daemon doesn't read makes `global.toml` or a catalog's `config.toml` fail to load. Otherwise a misspelled `exclude` would leave in the files it meant to leave out, and the daemon would send them to the model service. `keys.toml` has no unknown keys, since any name there is a key's name.

The error gives the line and never the key's text, since a person may have pasted an API key where a key's name belongs. If a key the file can hold is within two one-letter changes of the unknown one, the error suggests it:

```text
parse config.toml: line 3: unknown key; did you mean exclude?
```

An API key left in `global.toml` under a name the file doesn't read gives `parse global.toml: line <n>: unknown key`, with a suggestion only if that name is close to one the file reads. An API key pasted as the value of `key` is taken as a name, so the daemon reports that `keys.toml` has no key under the name that `global.toml` or a watched folder's entry sets, without quoting it. A file that has an unknown key is handled like any other file that doesn't load, as [When a file doesn't load](#when-a-file-doesnt-load) describes.

## When edits take effect

The daemon rereads `global.toml`, `keys.toml`, and every catalog's `.catalog/config.toml` on each crawl. It crawls when it starts and then once a minute, so an edit takes effect by the next crawl, without a restart. A crawl that comes due while the daemon is summarizing a file starts when that file is done, so an edit can wait longer than a minute. `catalog daemon --once` reads `global.toml` and `keys.toml` once, at the start, and the catalog configs during its one crawl.

Changing the model a catalog uses also changes what counts as a current summary there, so the daemon updates every summary in that catalog under the new model. A change to a watched folder's `model` updates the catalogs that take their model from that folder; a change to the top level's `model` updates every catalog that takes it from there.

## When a file doesn't load

A file that can't be read or doesn't parse doesn't stop the daemon. It records the error in its journal and shows it in `catalog status` as a `Config error` line, and it keeps the last settings that loaded:

- If `global.toml` fails, the daemon keeps the last `global.toml` that loaded, and doesn't load `keys.toml` until `global.toml` loads again. It still matches each watched folder in those settings by the folder on disk again on each crawl, as [watch](#watch) describes, and still checks the mode of `keys.toml`, as the world-accessible case below describes. Before one has loaded, it has no settings, so it watches no folder and summarizes nothing, and `catalog status` shows `Not summarizing: no settings loaded from global.toml`.
- If `keys.toml` fails, the daemon keeps the keys it loaded last, if any.
- If `global.toml` or `keys.toml` is world-accessible, the daemon also drops every API key it loaded, and summarizes nothing until you run `chmod o-rwx` on the file. It notices the mode when it rereads the file on its next crawl, as [When edits take effect](#when-edits-take-effect) describes, so it can go on summarizing with the old keys until then. The `Config error` line gives the mode in the form `ls -l` shows, for example `world-accessible (mode -rw-r--r--); to fix it, run chmod o-rwx on it`.
- If a catalog's `.catalog/config.toml` fails, the daemon keeps that catalog's `include` and `exclude` from the last config that loaded, combined with the current settings in `global.toml`. If none has loaded since the daemon started, it skips the catalog until the file loads. Its `Config error` line names the catalog's folder.

The errors never quote a key, a key's name from `keys.toml`, or any other value from the three files. The one exception is the folders listed in `watch`, which appear as paths:

- a relative folder in its `Config error` line, and a folder listed twice in its error, as [watch](#watch) describes
- the watched folders whose entries set a missing key, in its error, as [Without a key](#without-a-key) describes
- each watched folder the daemon isn't summarizing, in the pause lines of [`catalog status`](commands.md#status-output)
- a folder the daemon can't read, in a `Failing` line

When a file isn't valid TOML, the error gives the line, and the last key the parser read if that is a key the file can hold, for example `parse global.toml: line 4 (last key "exclude"): not valid TOML`, or `a value has the wrong type` in place of `not valid TOML`.

The daemon records a config error in the journal once, and records it again only after a crawl in which the problem was gone.
