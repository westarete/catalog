.PHONY: markdown markdown-check build test lint mutate

# Format all Markdown with Prettier, then check it with markdownlint-cli2.
# Always runs on the whole repo, with the versions pinned in mise.toml.
markdown:
	prettier --write --log-level warn "**/*.md"
	markdownlint-cli2 "**/*.md"

# What CI runs: check for invalid Markdown without rewriting anything. It
# skips Prettier, because untidy Markdown that still renders correctly is
# not a reason to fail a build.
markdown-check:
	markdownlint-cli2 "**/*.md"

build:
	go build ./...

test: lint
	go test ./...

lint:
	golangci-lint run ./...

# Mutation-test one package, for example: make mutate PKG=./internal/planner
# PKG goes to the shell in single quotes, with each quote in it escaped, so
# a package name can't run a command.
mutate:
	$(if $(PKG),,$(error PKG is required, e.g. make mutate PKG=./internal/planner))
	gremlins unleash --timeout-coefficient 50 '$(subst ','\'',$(PKG))'
