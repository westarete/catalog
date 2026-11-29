# Set up for development

This is for anyone working on `catalog` itself. You need [mise](https://mise.jdx.dev), which installs the versions of Go, golangci-lint, Gremlins, Node, and the Markdown tools that the repository pins. With Homebrew:

```sh
brew install mise
```

Then [activate mise in your shell](https://mise.jdx.dev/getting-started.html), so the commands below use the pinned versions.

Clone the repository, install its tools, and check that it builds clean:

```sh
git clone https://github.com/westarete/catalog.git
cd catalog
mise trust
mise install
make test
make markdown
```

[mise.toml](../../mise.toml) pins every tool except Go, which comes from the `toolchain` line in [go.mod](../../go.mod). CI installs the same versions. `make mutate PKG=./some/package` runs Gremlins, the mutation testing tool, on one package.

## Install the daemon from source

Until the first Homebrew release, this is how you run the daemon. Build it into the folder on your `PATH` where you keep programs you install yourself, putting that folder in place of `<folder>`:

```sh
go build -o <folder>/catalog ./cmd/catalog
```

Check that `command -v catalog` prints the path you just built to, then run `catalog setup`, which asks for your API key and the folders to watch and loads the launch agent. [Install and run the daemon](install-and-run.md#give-the-daemon-its-key-and-folders) shows the session.

After you pull a newer version, build over the program in place and run `catalog setup` again. If `keys.toml` and `global.toml` exist, setup asks nothing; it writes the property list again and restarts the agent, so the daemon runs your new build.

A Mac has one launch agent with the label `com.westarete.catalog`, so a source build and a Homebrew install share it. The agent runs whichever program ran `catalog setup` last, or the cask's installer, which runs `catalog setup --agent-only`. If setup replaces a property list that named a different program, it says which program the agent ran before and which it runs now. If both are installed, `command -v catalog` shows which one a bare `catalog` runs.

## Remove a source build

Removing a source build stops the launch agent and deletes its property list, your build, and then, if you want them gone, your settings and summaries. Run each step on its own.

Stop the agent (`man launchctl` describes `bootout`):

```sh
launchctl bootout gui/$(id -u)/com.westarete.catalog
```

Delete the property list:

```sh
rm ~/Library/LaunchAgents/com.westarete.catalog.plist
```

Delete the program you built, at the path you gave to `go build -o` (`<folder>/catalog`). Don't look it up with `command -v catalog`, which may name a Homebrew install instead:

```sh
rm <folder>/catalog
```

That leaves the state folder, which holds `keys.toml` with your API key, `global.toml`, the store of summaries of your documents, and the journal. The log is separate, at `~/Library/Logs/catalog.log`. To delete them too:

```sh
rm -r "$HOME/Library/Application Support/com.westarete.catalog"
```

```sh
rm ~/Library/Logs/catalog.log
```

The daemon keeps no list of your catalogs, so delete each `.catalog/catalog.md` yourself, along with any `.catalog/` folder you no longer want.
