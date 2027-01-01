# git-filterx

Removes every trace of a configured set of paths from a git repository, in place, with a verified backup taken first. Invoke as `git-filterx` or `git filterx`.

Use it to purge committed secrets, build output or other unwanted files from history, and to clean up commit messages and author identities.

## Install

git-filterx runs on Linux and macOS (x86-64 and ARM64) and needs git 2.36 or newer.

Install the latest release with [`bin`](https://github.com/aaronflorey/bin):

```sh
bin install github.com/aaronflorey/git-filterx
```

Or download an archive from the [releases page](https://github.com/aaronflorey/git-filterx/releases) and put `git-filterx` on your `PATH`.

To build from source with Go 1.27.4 or newer:

```sh
go install github.com/aaronflorey/git-filterx@latest
```

## Quick start

To remove committed `.env` files, preview first. Run this inside the repository:

```sh
git filterx scan --template dotenv
```

```text
Selected paths (1):
  .env  1 commit, 10 B  [template dotenv]

Refs that would change (1):
  refs/heads/main
```

Then rewrite the history. This deletes the selected files from the working tree too (`--keep` leaves them there), discards all reflogs and removes the `origin` remote unless you pass `--restore-origin`:

```sh
git filterx run --template dotenv
```

`run` asks for confirmation, backs up the repository, rewrites it and verifies the result. Afterwards:

1. Re-add the remote if needed, then force-push every branch and tag.
2. Re-clone every other copy. Fetching from a copy that still has the old history brings the files back.
3. Rotate any leaked credentials.
4. Delete the backup once you no longer need it. It still contains the removed files.

To undo the run instead, use `git filterx restore`.

## Commands

| Command | What it does |
| --- | --- |
| `scan` | Preview what `run` would change |
| `run` | Back up, rewrite history and verify |
| `find` | List paths in history that may be unwanted |
| `conventional` | Rewrite commit messages as [conventional commits](#conventional-commit-messages) |
| `restore` | Put a backup back; `--list` shows the available backups |
| `config init` | Write a starter config file |

Select paths for `scan` and `run` with `--template <name>` or `--include <glob>`, and protect paths with `--exclude <glob>`. The built-in templates are `credentials`, `dependencies`, `dotenv`, `editor-dirs`, `os-metadata` and `private-keys`. Run `git filterx <command> -h` for every flag (`git filterx <command> --help` makes git look for a man page).

`run` and `conventional` need `--yes` when there is no terminal to confirm on. Backups are stored in `$XDG_STATE_HOME/git-filterx/backups` (default `~/.local/state`); change this with `--backup-dir` or the `backup_dir` setting.

## Configuration

Config file: `$XDG_CONFIG_HOME/git-filterx/config.toml` (default `~/.config`). `git filterx config init` writes a starter file; `--config` or `GIT_FILTERX_CONFIG` selects another.

Precedence, lowest to highest: built-in defaults, config file, `GIT_FILTERX_*` environment variables, flags. With no config file the built-in templates are available but none is active.

Paths are selected when they match an active template entry or an `--include` glob and do not match an `--exclude` glob. `--template` replaces the configured default templates. Template entries are RE2 regexes (unanchored), or globs when prefixed with `glob:`, with the same semantics as `--include` (anchored at the repository root; `*` does not cross `/`, `**` does).

`strip_coauthors` lists RE2 regexes matched against the value (`Name <email>`) of each `Co-authored-by:` trailer; matching trailers are removed from every commit message whenever `run` executes, alone or alongside path removal.

`replace_authors` lists tables with `find` (an RE2 regex) and `replace` (its replacement text, where `$1` and `$name` expand to capture groups). Entries apply in order to the `Name <email>` identity of every commit's author and committer whenever `run` executes, alone or alongside path removal; timestamps are kept. Anchor `find` so it does not match its own replacement — a rule that still matches after applying would rewrite on every run and is refused before anything changes. Example: `[[replace_authors]] find = '@old.example.com>' replace = '@new.example.com>'`.

## Limiting the range

`scan`, `run` and `find` look at the whole history by default. `--since <commit|date>` limits them to commits after that commit, or since that date; `--local` limits them to commits no remote-tracking branch contains. Both can be combined. Commits outside the range keep their ids; a selected file they hold is removed by the first rewritten commit after them, and its content stays in the history left alone.

## Conventional commit messages

`git filterx conventional` rewrites the subject of every commit that is not already a conventional commit, preserving the body and footers exactly. Merge-commit messages are left alone, though their hashes still change when an ancestor is rewritten. `--dry-run` only lists the rewrites; like `run`, a real run backs up first and honours `--since` and `--local`.

The subject is rewritten by fixed rules, so the same message always gives the same result:

- One to three words before a colon become the scope as a slug: `Docker: add x` becomes `feat(docker): add x`, and `Language packs: fix x` becomes `fix(language-packs): fix x`. A `README:` prefix is always `docs(readme)`.
- A prefix that opens with a verb is part of the sentence, not a scope: `Remove dead code: x` becomes `feat: remove dead code: x`, and `Add: x` becomes `feat: add x`. Prefixes holding an issue reference, such as `Fix #33:`, are kept whole too.
- A near-conventional subject such as `feat:x`, `feat (core): x` or `Bugfix: x` keeps its type and scope.

Otherwise the earliest keyword after the prefix decides the type, then any keyword in the prefix, then `chore`:

| Type | Keywords |
| --- | --- |
| `feat` | add, create, remove, change, replace, new, implement, improve, allow, enable, support |
| `fix` | fix |
| `refactor` | refactor, rename, simplify |
| `revert` | revert |
| `docs` | doc, docs, documentation, readme |
| `ci` | ci, "github actions" |
| `test`, `perf`, `style`, `chore` | the type word itself |

## Finding unwanted files

`git filterx find` lists every path in history, including commits only the reflogs reach, that no `find_allow` regex matches, plus every path any template matches (active or not). The default `find_allow` covers common source, documentation and configuration files. Nothing is changed.

## Shell completion

`git filterx completion <bash|zsh|fish|powershell>` prints a completion script covering flags and template names.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Operation failed |
| 2 | Usage or configuration error |
| 3 | Refused before changing anything |
| 4 | Verification failed; the repository was changed |
| 130 | Interrupted |

## Error reporting

Nothing is reported unless `SENTRY_DSN` is set. When it is, operation and verification failures are sent to that Sentry-compatible server as error types and code locations, without error messages, so paths and remote URLs are not included.

## Development

Install [mise](https://mise.jdx.dev/), then:

```sh
mise trust && mise install
mise run setup    # download modules and install Git hooks
mise run test
mise run check    # lint and format checks; `mise run fix` applies fixes
mise run build    # bin/git-filterx
mise run install  # into ~/.local/bin
```

CI runs the lint checks, and `go vet` and `go test -race` on Linux and macOS against the minimum and the latest git release. Releases are cut from [conventional commits](https://www.conventionalcommits.org): merging the release pull request publishes the binaries.

## License

[MIT](LICENSE)
