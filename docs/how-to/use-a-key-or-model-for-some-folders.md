# Use a different key or model for some folders

This guide has the daemon summarize some of your watched folders with a different Anthropic API key, or a different model, than the rest. For example, you might keep your own projects in `~/src/personal` beside your employer's in `~/src/acme`, and want each folder's summaries charged to the account that owns its work. The same steps give one folder a cheaper model, or leave the same files out of every catalog in a folder.

You need the daemon installed and watching your folders, as [Install and run the daemon](install-and-run.md) describes. You make these changes in `keys.toml` and `global.toml`, in the state folder `~/Library/Application Support/com.westarete.catalog`. A catalog's own `config.toml` can't choose a key or a model; [Architecture](../explanation/architecture.md#settings) explains why.

## Add the second key

Open `keys.toml` and add the new key on a line of its own, under a name you choose. If you gave `catalog setup` your work key, the file already holds it under the name `default`:

```toml
default = "sk-example-not-a-real-key"
personal = "sk-example-another-made-up-key"
```

Everywhere else, you use the name, not the key.

## Give the folder its key

Open `global.toml`. `catalog setup` wrote your folders as a list:

```toml
watch = ["~/src/acme", "~/src/personal"]
```

Rewrite the list as a table keyed by folder, and give the folder the name of its key:

```toml
watch = {
  "~/src/acme" = {},
  "~/src/personal" = { key = "personal" },
}
```

Every catalog inside `~/src/personal` now uses the key named `personal`. `~/src/acme` sets nothing, so its catalogs keep using the key named `default`, or the one `key` names at the top of the file. List each folder only once: the daemon matches watched folders by the folder on disk, so it won't load a `global.toml` that lists one folder twice, even under two spellings, such as a symbolic link and the folder it points to.

A folder's entry takes the same settings as the top of `global.toml`, under the same names:

- To have another model write a folder's summaries, set `model` in its entry to the model's name. The daemon then updates every summary in that folder's catalogs under the new model, one model call for each file.
- To leave the same files out of every catalog in a folder, set `exclude` in its entry. Its patterns match from that folder, so `"~/notes" = { key = "personal", exclude = ["journal/private/**"] }` leaves out `~/notes/journal/private` whichever catalog in `~/notes` covers it.

An entry can span several lines:

```toml
watch = {
  "~/src/acme" = {},
  "~/src/personal" = { key = "personal" },
  "~/notes" = {
    key = "personal",
    exclude = ["journal/private/**"],
  },
}
```

## Make an exception inside a folder

If one folder inside a watched folder belongs to another account, list it too, with its own settings. Its `key` and `model` replace the outer folder's for the catalogs inside it. Add a `venture` key to `keys.toml` first, then list the inner folder:

```toml
watch = {
  "~/src/acme" = {},
  "~/src/acme/venture" = { key = "venture" },
  "~/src/personal" = { key = "personal" },
}
```

`include` and `exclude` work differently: the inner folder's lists add to the outer folder's, so a file that `~/src/acme` excludes stays out of the catalogs in `~/src/acme/venture` too. [How settings combine](../reference/configuration.md#how-settings-combine) gives the rules.

## Check that the daemon has every key

The daemon rereads both files on its next crawl, usually within a minute. Then run:

```sh
catalog status
```

Look at the `Settings:` and `Keys:` lines:

```text
Settings: /Users/alex/Library/Application Support/com.westarete.catalog/global.toml (valid)
Keys: /Users/alex/Library/Application Support/com.westarete.catalog/keys.toml (key set)
```

`(valid)` means the daemon loaded `global.toml`. If it shows `can't be read` instead, the error says what to fix, such as the line of a misspelled setting in a folder's entry, or a folder listed twice.

`(key set)` means `keys.toml` has every key your watched folders use. If it shows `(no key)`, a `Config error` line for `keys.toml` says where the name of a key the file lacks comes from. When it gives a watched folder, that folder's entry sets the name. When it gives `global.toml`, either `key` at the top of the file sets the name, or nothing sets it and the daemon looks for the key named `default`. A `Not summarizing:` line names each folder whose catalogs wait for that key:

```text
Config error: /Users/alex/Library/Application Support/com.westarete.catalog/keys.toml: no key under the name the watched folder /Users/alex/src/personal asks for
Not summarizing: /Users/alex/src/personal: no API key loaded from keys.toml
```

Check that the name in that folder's entry matches a name in `keys.toml`. Neither line shows the name, in case a key was pasted where its name belongs. The daemon goes on summarizing the catalogs in your other folders meanwhile.

[Configuration](../reference/configuration.md#watch) lists everything a folder's entry can hold, and [Commands](../reference/commands.md#status-output) describes the rest of the status.
