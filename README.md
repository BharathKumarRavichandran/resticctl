# resticctl

[![CI](https://github.com/BharathKumarRavichandran/resticctl/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/BharathKumarRavichandran/resticctl/actions/workflows/ci.yml)
[![Go 1.25+](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)

A profile-based command-line wrapper around [restic](https://restic.net/).
Profiles keep repositories, paths, credentials, and retention rules together.
resticctl can also stage SQLite, PostgreSQL, MongoDB, MySQL, MariaDB, and SQL
Server databases alongside ordinary files. Restic handles encryption, storage,
restore, and repository maintenance.

## Requirements

- restic
- Go 1.25 or newer to build from source

Build the binary from the repository root:

```sh
go build -o resticctl ./cmd/resticctl
```

On Windows, name the output `resticctl.exe`. Install the binary in a directory
on `PATH`, for example:

```sh
# Linux or macOS (user-local)
install -m 0755 resticctl ~/.local/bin/resticctl

# macOS or Linux (system-wide)
sudo install -m 0755 resticctl /usr/local/bin/resticctl
```

On Windows, place `resticctl.exe` in a directory listed in `PATH`.

## Setup

Create a profile:

```sh
resticctl create <profile>
```

This creates `profiles/<profile>.json` and
`profiles/<profile>.private.json`. The configuration directory is
`~/.config/resticctl` on Linux and macOS and `%APPDATA%\resticctl` on Windows.

Edit both files, then initialize the repository:

```sh
resticctl init <profile>
```

Preview and run a backup:

```sh
resticctl backup <profile> --dry-run
resticctl backup <profile>
```

The config directory can be changed with `--config-dir` or
`RESTICCTL_CONFIG_DIR`.

## Profile groups

Groups run an ordered list of profiles sequentially. Store each group in
`groups/<group>.json` under the configuration directory:

```json
{
  "name": "daily",
  "profiles": ["home", "databases"],
  "continue_on_error": true,
  "schedules": {
    "backup": {"cron": "0 2 * * *", "backend": "auto", "catch_up": true},
    "check": {"cron": "0 5 * * 0", "backend": "auto"}
  }
}
```

`name` is optional, but must match the filename when set. Profile names must be
unique within a group. By default, the first failure stops the group. With
`continue_on_error`, resticctl attempts every profile before returning failure.

```sh
resticctl group create daily home databases
resticctl group list
resticctl group show daily
resticctl group validate daily
resticctl group backup daily --dry-run
resticctl group backup daily
resticctl group check daily
resticctl group forget daily --prune
resticctl group prune daily
resticctl group copy daily
resticctl group status daily --action check
```

`group create` creates the directory and refuses to overwrite an existing
group. Scripts can use named selectors instead:

```sh
resticctl group create --group daily \
  --profile home \
  --profile databases \
  --continue-on-error
```

Do not mix positional group members with `--group` or `--profile` selectors.

Every member is resolved before execution, preventing partial runs caused by a
missing or invalid profile. Group execution is supported for the batch-safe
`backup`, `check`, `forget`, `prune`, and `copy` actions. Each member retains
its own lock and status; the group also has an aggregate lock and status.

Install a group schedule explicitly with `schedule install --group`, or declare
action schedules in the group's `schedules` object and reconcile them:

```sh
resticctl schedule install daily backup --group --cron "0 2 * * *"
resticctl schedule reconcile daily --group
resticctl schedule status daily backup --group
resticctl schedule remove daily backup --group
```

A group schedule installs one sequential group job, not one job per member.
Profile locks prevent that job from overlapping an independently running or
scheduled action for any member.

## Profile format

Profiles are JSON. Relative paths are resolved from the profile directory. `~`,
`$VAR`, and `${VAR}` are expanded; an unset variable is treated as an error.

```json
{
  "repository": "s3:https://s3.us-west-004.backblazeb2.com/my-bucket/restic",
  "private_file": "<profile>.private.json",
  "restic_args": ["--retry-lock", "2m"],
  "commands": {
    "backup": {"args": ["--exclude-caches", "--skip-if-unchanged"]},
    "mount": {"args": ["--allow-other"]},
    "rewrite": {"args": ["--dry-run"]}
  },
  "backup_paths": ["~/Documents", "~/Pictures"],
  "initialize_repository": false,
  "backup_args": [],
  "tags": ["personal"],
  "forget_args": [
    "--keep-daily", "7",
    "--keep-weekly", "5",
    "--keep-monthly", "12"
  ],
  "forget": {
    "cron": "@weekly",
    "backend": "auto",
    "catch_up": true,
    "prune": false
  },
  "check_args": [],
  "check_before": true,
  "check_after": false,
  "prune_before": false,
  "prune_after": true,
  "run_before": [
    {"command": ["/usr/local/bin/prepare-backup"], "timeout": "30s"}
  ],
  "run_after": [],
  "run_after_fail": [],
  "run_finally": [
    {"command": ["/usr/local/bin/finish-backup"], "timeout": "30s"}
  ],
  "schedule": {
    "backend": "auto",
    "cron": "0 2 * * *",
    "catch_up": true
  },
  "databases": {
    "sqlite": {
      "notes": {
        "path": "~/Library/Application Support/notes/data.sqlite3"
      }
    }
  }
}
```

`restic_args` are Restic global flags and are placed before every supported
Restic subcommand. `commands` contains persistent, command-specific raw argument
vectors. The legacy `backup_args`, `check_args`, and `forget_args` fields remain
supported for compatibility.

Argument precedence is: resticctl defaults, legacy command arguments, the
matching `commands` section, then CLI arguments. Restic decides whether a
repeated option is valid. A child profile's command arguments replace the
inherited array.

`backup_paths` contains ordinary files and directories to include. Database
settings live under `databases`, grouped by provider. For a database-only
profile, set `backup_paths` to `[]`.

A profile can instead back up one streamed file from standard input:

```json
{
  "backup_paths": [],
  "stream": {"filename": "exports/archive.tar"}
}
```

Or it can run a producer directly, without a shell or plaintext staging file:

```json
{
  "backup_paths": [],
  "stream": {
    "filename": "exports/database.dump",
    "command": ["pg_dump", "--format=custom", "application"]
  }
}
```

Streaming cannot be combined with `backup_paths` or database staging. Standard
input cannot be scheduled, but a configured producer command can. Hooks,
cancellation, dry runs, and status recording work as they do for other backups.

Set `initialize_repository` to `true` to create a missing repository during the
first backup. Initialization occurs only when Restic explicitly reports that
the repository does not exist; authentication, permission, network, and other
probe failures stop the backup. Dry runs never initialize. If the installed
Restic version or backend does not emit the expected diagnostic, run
`resticctl init` manually. A second probe avoids racing another process that
initializes the repository concurrently.

Named `copies` replicate this profile's snapshots to independently
authenticated secondary repositories:

```json
{
  "copies": {
    "offsite": {
      "repository": "b2:company-offsite:/restic",
      "private_file": "home.offsite.private.json",
      "initialize_repository": true,
      "copy_chunker_params": true,
      "snapshot_ids": [],
      "hosts": [],
      "tags": [],
      "paths": [],
      "args": []
    }
  }
}
```

Copy targets accept `private_file` overlays containing `repository` and
`credentials`, or inline `credentials`, using the same shape as the primary
profile. Copy private-file selections and inline credentials are not inherited;
child profiles must bind credentials for every inherited target. Set a target
to `null` to disable it in a child profile.
Run one target with
`resticctl copy home offsite`, omit the target when exactly one exists, or use
`resticctl copy home --all`. Every copy automatically selects the profile tag;
configured snapshot IDs and filters narrow that selection further. Source and
destination password sources are materialized separately and never placed
directly in command arguments. An existing aggregate copy schedule runs every
target. Direct runs use the profile-wide action lock and maintain status per
target, readable with `resticctl status home --action copy --target offsite`.

See [`migrate`](#migrate) to promote a copy target to the primary repository.

The optional `runtime` object applies host-safety policy to backup, forget,
check, and recorded Restic jobs:

```json
{
  "runtime": {
    "priority": "background",
    "minimum_available_memory": 536870912,
    "prevent_sleep": true,
    "require_ac_power": true,
    "require_network": true,
    "lock": {
      "path": "locks/storage.lock",
      "mode": "wait",
      "wait": "5m",
      "stale_after": "12h",
      "stale": "fail"
    },
    "repository_lock_recovery": {
      "enabled": true,
      "dry_run": false,
      "min_age": "12h"
    }
  }
}
```

`priority` is portable (`normal` or `background`). Unix also supports
`"nice": 10`; Linux supports `"ionice":
{"class":"best-effort","level":7}`; and Windows supports
`"windows_priority":"below-normal"` (`idle`, `normal`, `above-normal`, and
`high` are also valid). Memory values are bytes.
AC power is checked only for scheduled jobs, and networking only for remote
repositories. Lock mode is `fail`, `wait`, or `ignore`. A stale local lock is
never cleared unless `stale` is explicitly `clear`, its age exceeds
`stale_after`, it belongs to this host, and its PID is inactive. Repository
lock recovery applies the same age, host, and process checks before asking
Restic to remove stale locks; use `dry_run` to inspect eligibility without
unlocking. Host state and local locks are restored on failure or cancellation.

Profiles that are committed to source control can keep deployment details in a
private override file:

```json
{
  "repository": "local:development",
  "private_file": "profile.private.json",
  "databases": {
    "postgresql": {
      "accounts": {
        "connection": {
          "database": "development_accounts",
          "hosts": ["localhost:5432"],
          "username": "developer"
        },
        "table_patterns": ["public.customers"]
      }
    }
  }
}
```

The mode-0600 private file supplies or overrides deployment values by logical
database name:

```json
{
  "repository": "s3:https://s3.example.net/private-backups",
  "credentials": {
    "environment": {"AWS_ACCESS_KEY_ID": "...", "AWS_SECRET_ACCESS_KEY": "..."},
    "password": {"command": ["secret-tool", "lookup", "application", "restic"]}
  },
  "databases": {
    "postgresql": {
      "accounts": {
        "connection": {
          "database": "production_accounts",
          "hosts": ["pg1.internal:5432", "pg2.internal:5432"],
          "username": "backup",
          "password": {"file": "/private/postgres-password"}
        }
      }
    }
  }
}
```

The private file mirrors the public profile's repository, credentials, and
database structure, but may contain only deployment overrides—not backup
policy. Database providers merge by backup name. Private scalars override
public values; host lists, password sources (`value`, `file`, or `command`),
and the repository `environment` map replace their public counterparts as
units. Resolved profiles preserve this structure and render private values
as `"<redacted>"`.

PostgreSQL, MongoDB, MySQL, MariaDB, and SQL Server can be staged by client programs
installed on the machine running `resticctl`:

```json
{
  "databases": {
    "concurrency": 2,
    "postgresql": {
      "accounts": {
        "connection": {
          "database": "app",
          "hosts": ["pg1.example.net:5432", "pg2.example.net:5432"],
          "username": "backup"
        },
        "options": {"require_primary": true},
        "globals": true,
        "table_patterns": ["public.customers", "public.orders"],
        "args": ["--no-owner"]
      }
    },
    "mongodb": {
      "events": {
        "connection": {
          "database": "events",
          "hosts": ["mongo1.example.net:27017", "mongo2.example.net:27017"],
          "username": "backup"
        },
        "options": {
          "replica_set": "events-rs",
          "config_file": "mongo-backup.yaml"
        },
        "collection": "activity",
        "exclude_collections": [],
        "args": []
      }
    },
    "mysql": {
      "orders": {
        "connection": {
          "database": "shop",
          "hosts": ["mysql-router.example.net:3306"],
          "username": "backup"
        },
        "routines": true,
        "events": true,
        "triggers": true,
        "tables": []
      }
    },
    "sqlserver": {
      "warehouse": {
        "connection": {
          "database": "reporting",
          "hosts": ["reporting-listener.example.net:1433"],
          "username": "backup"
        },
        "backup_directory": "/var/opt/mssql/backup",
        "compress": true,
        "args": []
      }
    }
  }
}
```

`pg_dump`, `pg_dumpall`, `mongodump`, `mysqldump`, and `sqlcmd` are resolved on
`PATH`. Use `executable` or `globals_executable` for an explicit path, and set a
MySQL entry's `executable` to `mariadb-dump` when appropriate.
Hosts may be localhost, remote DNS/IP endpoints, or a supported Unix-socket
path. Client arguments are passed directly without a shell; output, archive,
URI, and password options are reserved so profiles cannot bypass secure
staging or place credentials in process arguments.

Check configuration and database-client availability without connecting to a
database:

```sh
resticctl validate <profile>
```

The same preflight runs before backups, schedule installation, and scheduled
execution. Use absolute client paths for scheduled database backups. Forget-only
schedules do not require database clients. Dumps run sequentially by default;
set `databases.concurrency` above one to limit concurrent external dumps.

Legacy top-level `database_concurrency`, `sqlite_databases`,
`postgresql_databases`, `mongodb_databases`, `mysql_databases`, and
`sqlserver_databases` fields remain supported for compatibility. Do not mix
them with `databases` in the same profile inheritance chain.

### Profile inheritance

A profile can inherit shared settings from another profile in the same config
directory:

```json
{
  "parent": "shared",
  "repository": "local:/backups/laptop",
  "private_file": "laptop.private.json",
  "backup_paths": ["~/Documents"],
  "tags": ["laptop"]
}
```

Inheritance may be nested. Scalar fields explicitly present in a child replace
the parent value, including boolean fields set to `false`. Every array follows
the same rule: an array supplied by the child replaces the inherited array, an
empty array clears it, and an omitted array preserves it. This applies to paths,
arguments, tags, hooks, host lists, and database selection lists.

Objects merge recursively, including database entries, command sections,
`schedule`, `forget`, and `monitoring`. Entries with keys omitted by the child
remain inherited. Password source objects replace as a unit so sources cannot
be accidentally combined. Set an optional object to `null` to clear it.

`private_file` and inline `credentials` are never
inherited. A directly used profile must configure one of them; a profile used
only as a parent may omit credentials. Parent names follow profile-name rules.
Missing or invalid parents and inheritance cycles are rejected. Validation runs
on the merged profile before credentials are loaded or commands run.

## Credentials

For Backblaze's S3-compatible API, put the application key in `credentials`
inside the private file:

```json
{
  "credentials": {
    "environment": {
      "AWS_ACCESS_KEY_ID": "your-key-id",
      "AWS_SECRET_ACCESS_KEY": "your-application-key"
    },
    "password": {
      "command": ["secret-tool", "lookup", "application", "restic", "profile", "<profile>"]
    }
  }
}
```

`password.command` is run directly, without a shell. On macOS, for example:

```json
{
  "credentials": {
    "password": {
      "command": ["security", "find-generic-password", "-a", "<device>", "-s", "restic-<profile>", "-w"]
    }
  }
}
```

The Keychain entry must exist before running `resticctl init`. Check for it
without printing the password:

```sh
security find-generic-password -a "<device>" -s "restic-<profile>" >/dev/null \
  && echo "Keychain entry found" \
  || echo "Keychain entry not found"
```

Create the entry interactively; macOS prompts for the repository password:

```sh
security add-generic-password -a "<device>" -s "restic-<profile>" -w
```

A password file also works:

```json
{
  "credentials": {
    "password": {
      "file": "~/.config/resticctl/<profile>.password"
    }
  }
}
```

Set exactly one of `password.value`, `password.file`, or `password.command`.

On Unix, password files, private override files, and profiles
that contain inline secrets must be owned by the current user and inaccessible
to group and other users. Public profiles without inline secrets may use normal
read permissions. `resticctl create` uses mode `0600` for the files it creates.
Password and MongoDB config files are checked and read through the same open
file when they are used. Restic and `mongodump` then receive a private
temporary copy, so a file replaced after the check is never used.

## Commands

```text
resticctl create <profile>
resticctl profile rename <old> <new> [--dry-run]
resticctl list
resticctl show <profile> [--explain]
resticctl init <profile>
resticctl validate <profile>
resticctl backup <profile> [--dry-run]
resticctl copy <profile> [target] [--all] [--dry-run]
resticctl migrate plan <profile> <target>
resticctl migrate sync <profile> <target>
resticctl migrate verify <profile> <target> [--test-restore]
resticctl migrate cutover <profile> <target> --yes [--test-restore]
resticctl snapshots <profile>
resticctl stats <profile> [--mode <mode>]
resticctl ls <profile> <snapshot> [path...]
resticctl find <profile> <pattern>...
resticctl diff <profile> <snapshot-a> <snapshot-b>
resticctl dump <profile> <snapshot> <path>
resticctl key list <profile>
resticctl key add <profile>
resticctl key remove <profile> <key-id>
resticctl check <profile>
resticctl forget <profile> [--dry-run] [--prune]
resticctl restore <profile> <snapshot> <target> [--dry-run]
resticctl status <profile> [--action backup|check|forget|prune|copy] [--history N] [--json]
resticctl schedule install <profile> [backup|check|forget|prune|copy] [--calendar "<expression>" ...] [--backend auto|cron|launchd|systemd|windows] [--catch-up] [--write-profile] [--dry-run]
resticctl schedule reconcile <profile> [--dry-run]
resticctl schedule reconcile --all [--dry-run]
resticctl schedule list [profile] [--json]
resticctl schedule status <profile> [backup|check|forget|prune|copy] [--json]
resticctl schedule remove <profile> [backup|check|forget|prune|copy] [--dry-run]
resticctl schedule install <group> [backup|check|forget|prune|copy] --group ...
resticctl schedule reconcile <group> --group [--dry-run]
resticctl schedule status <group> [backup|check|forget|prune|copy] --group [--json]
resticctl schedule remove <group> [backup|check|forget|prune|copy] --group [--dry-run]
resticctl run <profile> <restic-command> [args...]
resticctl completion <shell>
```

### `create`

Creates a profile and its matching private configuration file.

### `profile rename`

Renames a profile and updates local references to it. This includes conventional
`<profile>.private.json` files, child profile parent references, group membership,
run status, status history, monitoring files under `monitoring/<profile>/`,
and installed schedules. Managed monitoring output paths and scheduler log paths
follow the new name; explicitly configured outputs elsewhere keep their paths,
but their status records and `resticctl_` samples are relabelled to the new
name, replacing any stale samples already recorded under it.
Historical event log entries retain their original identity. Other referenced private
files keep their existing names. The command refuses to overwrite destination
files or schedules; use
`--dry-run` to preview the changes.

Existing Restic snapshots keep their original `profile:<name>` tags. Renaming a
profile does not modify repository data.

### `list`

Lists the profiles found in the configuration directory.

### `show`

Prints the resolved profile as JSON after inheritance, defaults, path expansion,
and validation. Credentials and private values remain in place but appear as
`"<redacted>"`. Redaction also covers repository URL passwords, queries, and
fragments, plus monitoring endpoint paths, queries, headers, bodies, and body
templates. Other public values—including hooks and Restic arguments—are shown
as configured and must not contain secrets.

Add `--explain` to wrap the profile with field-level provenance showing whether
each public configuration field was defined, inherited, overridden, replaced,
or cleared:

```sh
resticctl show --profile child --explain
```

The positional form, `resticctl show child --explain`, is equivalent.

### `init`

Initializes the restic repository configured by the profile. Run this once
before the first backup.

### `validate`

Validates the merged profile, credentials, and configured database-client
availability without connecting to a database or repository.

### `backup`

Backs up the profile's files, staged databases, or configured input stream.
`--dry-run` passes the option to Restic without writing a snapshot.

Backup orchestration is configured with `check_before`, `check_after`,
`prune_before`, and `prune_after`. The order is check-before, prune-before,
backup, check-after, then prune-after; execution stops at the first failure.
Prune options apply `forget_args` to this profile and run Restic `forget
--prune`, so they require non-empty `forget_args`. During `--dry-run`, checks
still run and both backup and retention operations receive `--dry-run`.

Database staging exists only for the backup step. resticctl creates snapshots
or dumps immediately before Restic runs, then removes them before any
check-after or prune-after operation.

Backup hooks use argument vectors and never invoke a shell implicitly. Each
hook is an object with a non-empty `command` array and an optional Go-style
`timeout` such as `30s` or `5m`; the default timeout is five minutes. Hooks run
in their configured order. Runtime source and database-client checks happen
after `run_before`, allowing it to mount or create a configured source.
`run_before` failures stop the backup, `run_after` runs only after the full
backup workflow succeeds, `run_after_fail` runs when a before hook, runtime
validation, workflow, or after hook fails, and `run_finally` runs on both
success and failure. A hook failure is returned to the caller and stops later
hooks in the same phase. Failure and finally hooks are still given a bounded
opportunity to run after cancellation. Temporary database staging and Restic
password files are cleaned before failure/finally processing. On Unix,
cancellation interrupts Restic and its child processes first so Restic can
release its repository lock, and kills them only if they are still running
after 10 seconds. Repeated interrupt signals do not cut that cleanup short.

### `copy`

Copies this profile's snapshots to a target configured under `copies`. Specify
a target name, omit it when the profile has exactly one target, or use `--all`.
`--dry-run` validates the workflow without copying or initializing a repository.

Copy always selects the profile's `profile:<name>` tag. The target's
`snapshot_ids`, `hosts`, `tags`, `paths`, and `args` narrow that selection.

### `migrate`

Promotes a configured copy target to the profile's primary repository:

```sh
resticctl migrate plan home offsite
resticctl migrate sync home offsite
resticctl migrate verify home offsite
resticctl migrate verify home offsite --test-restore
resticctl migrate cutover home offsite --yes
```

- `plan` validates the profile and prints redacted source and destination
  details.
- `sync` incrementally copies the snapshots selected by the target.
- `verify` confirms that every selected source snapshot exists at the
  destination, then runs `restic check` there.
- `cutover` verifies again, promotes the destination, and retains the former
  source as `rollback-<target>`. It never deletes source data.

`--test-restore` restores one destination snapshot with content verification in
a private temporary directory. This can require substantial time, disk space,
bandwidth, and cloud egress. The temporary plaintext is removed after success,
failure, or cancellation, and profile restore arguments cannot redirect it.

Cutover requires inline source credentials declared by the selected profile.
The destination may use inline credentials or a private overlay. Cutover
promotes the destination's declared fields, so an overlay's `private_file`
reference moves to the profile and its secrets stay in the overlay.
Source profiles using private overlays must be cut over manually after
verification to preserve their database deployment overrides. Cutover rejects
configuration changes made during verification; rerun it with the updated
configuration.

Native B2 and S3 credentials for different accounts conflict because Restic
copies both repositories in one process. For cross-account migration, configure
distinct `rclone:` remotes that share a private rclone configuration.

### `snapshots`

Lists backups with their IDs, dates, hosts, paths, and tags. Pass an ID or
`latest` to `restore`:

```sh
resticctl snapshots <profile>
resticctl restore <profile> latest <restore-directory>
```

### `check`

Checks the repository for errors without changing retention or removing files.

### Repository inspection

`stats` and `find` restrict snapshot selection to the profile's
`profile:<name>` tag. `ls` and `dump` use that tag when resolving `latest`;
explicit snapshot IDs can refer to any snapshot in the repository. `diff`
compares two explicitly selected snapshots. `dump` writes a selected file to
standard output, or a directory as a tar archive; use `--target` to write it to
a file and `--archive zip` for ZIP output. Run each command with `--help` for
its filtering and formatting flags.

### `key`

`key list` lists repository keys. `key add` unlocks the repository with the
profile password, then securely prompts twice for a new password. `key remove`
removes a key; Restic refuses to remove the one in current use. These commands
change key metadata, not snapshots or backed-up data.

### `forget`

Applies the profile's retention rules to remove old snapshot references.
`--dry-run` previews the changes. Add `--prune` to remove unreferenced data;
pruning can take a while and requires delete access to the repository.

### `restore`

Restores a snapshot into `<target>`. Use a snapshot ID or `latest` and add
`--dry-run` to preview the restic command.

### `completion`

Generates a shell completion script. Follow the instructions printed by
`resticctl completion --help` to install it for your shell.

## Scheduling and status

Install a daily backup at 02:00:

```sh
resticctl schedule install <profile> --cron "0 2 * * *"
```

The schedule can instead be declared in the profile:

```json
{
  "schedule": {
    "backend": "auto",
    "cron": "0 2 * * *",
    "catch_up": true
  }
}
```

Then install the generated scheduler job with:

```sh
resticctl schedule install <profile>
```

Reconcile every schedule declared by one profile, or by every discovered
profile, with:

```sh
resticctl schedule reconcile <profile>
resticctl schedule reconcile --all
```

Reconciliation installs or updates the declared backup and forget schedules.
It also removes a previously installed backup or forget schedule when the
corresponding profile object has been removed. Use `--dry-run` to render jobs
and report removals without changing scheduler or state files. Scheduler policy
set during installation, such as permission, logging, locking, and activation,
is preserved when the profile schedule is reconciled.

Explicit command flags override the corresponding profile values.

Retention can have its own independent schedule:

```json
{
  "forget_args": ["--keep-daily", "7", "--keep-monthly", "12"],
  "forget": {
    "cron": "@daily",
    "backend": "auto",
    "catch_up": true,
    "prune": false
  }
}
```

Install and inspect that job separately:

```sh
resticctl schedule install <profile> forget
resticctl schedule status <profile> forget
```

`schedule install` changes only the native scheduler by default and warns when
`schedule reconcile` could change or remove the job. Use `--write-profile` to
also persist `cron`, `backend`, `catch_up`, and forget `prune` settings:

```sh
resticctl schedule install <profile> backup --cron "0 2 * * *" --catch-up --write-profile
resticctl schedule install <group> forget --group --cron "0 3 * * *" --prune --write-profile
```

Profiles support backup and forget schedules; groups support all scheduled
actions. Since the JSON schema stores one cron expression per action,
`--write-profile` rejects multiple calendars and cannot be combined with
`--dry-run`. Scheduler policy flags remain installation-only and are preserved
by reconciliation. Credentials and other execution or display flags are never
written. Inherited profiles receive only the requested child override.

Set `prune` only when scheduled pruning is intentional; pruning is more
resource-intensive and requires repository delete access.
The older `forget.schedule` field remains accepted as an input alias for
compatibility, but new and generated profiles should use `forget.cron`. Setting
both fields is rejected.

The `auto` backend selects launchd on macOS, Task Scheduler on Windows, and cron
on other Unix-like systems. Select systemd explicitly with `--backend systemd`.
Repeat `--calendar` for multiple expressions; `--cron` is an alias for one.
`--dry-run` renders the definition without writing scheduler or state files.

The portable calendar syntax is a standard five-field cron expression in local
time: minute, hour, day of month, month, and day of week. Cron preserves the
expression. systemd translates all five fields to `OnCalendar`, converting
weekdays to names and expanding lists, ranges, and steps. launchd
supports only a number or `*` in each field. Windows currently supports daily
or hourly expressions (day, month, and weekday must be `*`). Lists, ranges,
steps, and names are therefore not portable and are rejected by backends that
cannot represent them.
The portable aliases `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`, and
`@annually` are also accepted, as are the same names without `@`. Aliases are
normalized to five-field expressions before installation.

With `catch_up`, resticctl runs at most one overdue action when the scheduler
starts again. It compares the schedule with the action's last successful run
rather than replaying every missed occurrence.
Cron uses an additional `@reboot` entry. launchd uses `RunAtLoad` after login
and also coalesces calendar events missed while the laptop was asleep into one
event after wake. A powered-off machine cannot run the job until cron starts
during boot or the launchd agent loads after login.

For an action with no recorded success, catch-up timing starts from the time its
schedule was installed. Installing a launchd job therefore does not immediately
run a new backup or retention operation merely because no prior status exists.

Inspect or remove the schedule with:

```sh
resticctl schedule list [profile] [--json]
resticctl schedule status <profile>
resticctl schedule remove <profile>
resticctl schedule uninstall <profile>
```

`schedule status` verifies the installed job and reports drift. Run `schedule
install` again to reconcile a missing or edited job. `schedule list` checks all
recorded jobs and reports each as `ok` or `drift`. `uninstall` is an alias for
`remove`; both support `--dry-run`.

Generated jobs contain only the absolute resticctl path, configuration
directory, target name and type, and scheduled action. Repository and database
credentials are loaded at runtime and are never written into the scheduler
configuration. The current `PATH` is captured when installing a schedule so
the scheduled process can find restic and configured credential commands;
reinstall after changing tool locations.

On macOS, persistent plist files are installed as
`~/Library/LaunchAgents/io.resticctl.<action>.<profile>.plist`. Cron jobs remain
in the current user's crontab. `--crontab-file` targets an explicit file; with
`--permission system`, each entry includes the required `--user` column.
systemd supports user and system units, while Task Scheduler supports
logged-on-user and system principals. launchd and the user crontab always run
as the installing user, so they reject `--permission system` and `--user`.
`--no-start` and `--no-enable` control activation where the backend separates
installation from activation. A launchd job installed with `--no-enable` is
marked `Disabled` so it is not loaded at login, and must also use `--no-start`.
Cron has no separate activation step, so either flag installs the job's lines
commented out with a `# disabled:` prefix; reinstall without the flags to
activate it.
Equivalent calendar expressions are installed once, day-of-week `7` means
Sunday, and expressions that can never fire are rejected. As in standard cron, a
day field starting with `*` (such as `*/2`) must match together with the other
day field, so `0 0 */2 * 1` runs only on odd-numbered days that are Mondays.
Two restricted day fields, such as `0 0 1 * 1`, match when either matches.

`--priority background`, `--log`, `--lock-mode wait --lock-wait <duration>`,
`--require-network`, and `--require-ac-power` configure execution policy.
Availability conditions are emitted only using facilities offered by the
selected backend; cron cannot enforce network or power conditions itself.
Non-secret installed-schedule metadata remains
under `<config-dir>/schedules/profiles/<name>/<action>.json` (or
`schedules/groups/<name>/<action>.json` for groups).

Each non-dry-run backup, check, forget, prune, or copy action records its
command, state, start and finish times, duration, exit code, error category,
Restic warning state, and last successful completion time in a private file
at `<config-dir>/status/profiles/<name>/<action>.json`. Group status uses
`status/groups/<name>/`; copy-target status uses
`status/profiles/<name>/copies/<target>/copy.json`. History is stored in a
`history/` directory beside each action file, and the profile lock is `run.lock`.
A bounded per-command history is retained;
operations for the same profile are locked so overlapping runs fail safely.
View the latest result or history with:

```sh
resticctl status <profile>
resticctl status <profile> --action forget
resticctl status <profile> --action backup --history 10
resticctl status <profile> --json
```

Status files intentionally do not store command output, error messages,
repository locations, source paths, credential values, sensitive HTTP headers,
or temporary credential-file names. Dry runs do not replace status.

### Monitoring, notifications, and logs

Every recorded profile action exports `latest.json`, `metrics.prom` (Prometheus
textfile), and `events.jsonl` under `<config-dir>/monitoring/<profile>/` by default.
Each action also writes its own latest status: `latest-backup.json`,
`latest-forget.json`, `latest-check.json`, `latest-prune.json`, or
`latest-copy.json`. These retain the latest result for that action even when
another action runs. `latest.json` continues to show the most recent action.
Backup runs also capture aggregate statistics. Group runs export monitoring for
each member profile. Dry runs do not write monitoring output.

The optional `monitoring` object overrides these defaults. Set `status_file` or
`prometheus_textfile` to `""` to disable that export, `logs` to `[]` to disable
logging, or `backup_statistics` to `false` to disable backup statistics.
Set `"monitoring": null` to disable all monitoring exports. Prometheus textfiles
require a collector to scrape them; no monitoring server is installed.
Textfiles retain the latest result for each profile, command, and copy destination.
`resticctl_run_last_success_timestamp_seconds` keeps the time of the latest
successful run, so alerts can detect missed backups even after failed runs.
Copy destinations use separate Pushgateway groups, with `profile`, `command`,
`target_type`, and `target_name` grouping labels supplied by resticctl. Removed
destinations remain in the textfile or Pushgateway until those metrics are cleared.
JSON status files continue to contain only the latest exported result.
Delivery failures are non-fatal and never replace the Restic action's result.
For example:

```json
{
  "monitoring": {
    "history_limit": 100,
    "warning_policy": "warning",
    "backup_statistics": true,
    "status_file": "/var/lib/node-exporter/resticctl.json",
    "prometheus_textfile": "/var/lib/node-exporter/resticctl.prom",
    "pushgateway": {
      "url": "https://push.example.invalid",
      "job": "resticctl",
      "labels": {"site": "primary"},
      "timeout": "10s",
      "headers": {"Authorization": "Bearer <token>"},
      "ca_file": "monitoring-ca.pem"
    },
    "http": [{
      "name": "operations",
      "url": "https://monitor.example.invalid/restic",
      "actions": ["backup", "check", "forget", "prune", "copy"],
      "phases": ["send-before", "send-after", "send-after-fail", "send-finally", "warning"],
      "method": "POST",
      "headers": {"Authorization": "Bearer <token>"},
      "body_template": "{\"profile\":{{printf \"%q\" .Status.Profile}},\"state\":{{printf \"%q\" .Status.State}}}",
      "timeout": "10s",
      "ca_file": "monitoring-ca.pem"
    }],
    "logs": [
      {"type": "console"},
      {"type": "file", "path": "resticctl-events.jsonl"},
      {"type": "local-syslog"},
      {"type": "remote-syslog", "network": "udp", "address": "logs.example.invalid:514"}
    ]
  }
}
```

Relative monitoring output paths resolve under
`<config-dir>/monitoring/<profile>/`; for example, `"status_file": "latest.json"`
writes `monitoring/<profile>/latest.json` plus the per-action files, and
`"path": "events.jsonl"` writes `monitoring/<profile>/events.jsonl`. Absolute
output paths are used as configured.
Per-action filenames insert `-<action>` before the configured status file's
extension; for example, `exports/status.json` also produces
`exports/status-backup.json`. Setting `status_file` to `""` disables both shared
and per-action JSON exports. Files are created when the corresponding action
finishes; existing run history is not backfilled. Manual copies to different
targets share `latest-copy.json`; its `target_name` identifies the last target.
CA paths still resolve beside the profile. Output files and log files are private.
The directory layout replaces the former flat state filenames; migrate existing
state files and monitoring output paths before installing this version.
HTTP targets support `GET`, `POST`, `PUT`, and `PATCH`;
omitting `phases` selects `send-finally`, and omitting `actions` selects every
recorded action. `body` sends literal content, while `body_template` uses Go's
data-only text templating against `.Phase` and `.Status`. It cannot execute
commands or access the loaded profile and credentials. Custom CA files must be
regular files and are bounded before loading.

Restic exit code 3 is governed by `warning_policy`: `failure` returns a failed
action, `warning` returns success with status state `warning`, and `success`
returns success with state `succeeded`. When a failed action ends with a Restic
exit code, resticctl exits with that code, so scripts can tell a partial
snapshot (3) from a missing repository (10), a lock failure (11), or a wrong
password (12). Its own failures exit with 1, usage errors with 2, and signals
with 128 plus the signal number (130 on Windows). All three warning policies retain
`restic_warning: true`; HTTP targets with phase `warning` act as non-fatal
warning handlers. When `backup_statistics` is enabled, resticctl requests
Restic JSON output and stores only aggregate counters and byte totals, never
snapshot paths or IDs. JSON status, Prometheus textfiles, and Pushgateway
metrics contain the same redacted status model.

## Database backups

Each entry in `databases.sqlite` is copied with SQLite's online backup API and
checked with `PRAGMA integrity_check`. The copies appear in the snapshot as:

```text
databases/<name>.sqlite3
```

The temporary copies are removed when restic finishes or the process receives a
termination signal. A dry run still creates them, but does not keep them.

PostgreSQL custom-format dumps are stored as `databases/<name>.dump`. When
`globals` is enabled, roles and other cluster-wide objects are stored as
`databases/<name>-globals.sql`. After restoring a restic snapshot, restore them
with client tools appropriate to the target server, for example:

```sh
psql --file databases/accounts-globals.sql postgres
pg_restore --dbname app --clean --if-exists databases/accounts.dump
```

For a PostgreSQL failover list, `options.require_primary` asks libpq to accept
only a server that supports read-write transactions. This prevents a successful
backup from silently landing on a standby when the listed roles change.

MongoDB dumps are stored below `databases/<name>/` and can be restored with:

```sh
mongorestore --config /private/mongo-restore.yaml --drop databases/events
```

MySQL and MariaDB dumps are stored as `databases/<name>.sql`. Restore with the
matching client and a private option file:

```sh
mysql --defaults-extra-file=/private/mysql-restore.cnf shop < databases/orders.sql
# MariaDB: mariadb --defaults-extra-file=/private/mysql-restore.cnf shop < databases/orders.sql
```

SQL Server native backups are stored as `databases/<name>.bak`. Restore them
with SQL Server tooling after copying the file to a path visible to the target
server.

Database passwords belong in each database's `connection.password`, either in
its public configuration or its `private_file` overlay. Password sources accept
`value`, `file`, or `command`. resticctl delivers passwords using the provider's
secure mechanism. MongoDB passwords live in the private YAML file named by
`options.config_file`. Credentials are never added to generated schedules or
client argument values. The MongoDB config file must be private under the
platform checks used for profile credentials.

For MySQL/MariaDB, resticctl writes the password and configured
`username` to a temporary mode-0600 client option file, passes that file as the
client's first option, blanks inherited `MYSQL_PWD`, and removes the file as
soon as the dump exits. Use `socket` for a Unix socket, or `host` and optional
`port` for TCP; `host` and `socket` are mutually exclusive. PostgreSQL
`table_patterns` use `pg_dump` pattern semantics. MySQL/MariaDB `tables` contain
literal table names. MongoDB `collection` limits an entry to one named
collection, while `exclude_collections` dumps the database in one invocation
but omits the listed collections. These fields are mutually exclusive. Empty
or omitted selection fields dump the whole configured database. Routines,
events, and triggers are excluded from MySQL/MariaDB dumps unless their
corresponding booleans are enabled.

SQL Server backups use `sqlcmd` to run `BACKUP DATABASE` with `COPY_ONLY` and
`CHECKSUM`; `compress` adds `COMPRESSION`. The configured database name is
quoted as an identifier, and `SQLSERVER_PASSWORD` is exposed to the client only
as `SQLCMDPASSWORD`. Because SQL Server writes native backups on the server,
`backup_directory` must be an existing directory visible at the same absolute
path to both SQL Server and resticctl. The provider copies the completed backup
into private Restic staging and removes the shared temporary file. On Unix the
directory must not be accessible by users outside its owner and group; on
Windows it must have an explicit, inheritance-protected ACL. A typical
ACL must not grant access to Everyone, Authenticated Users, or the built-in
Users group. A typical remote SQL Server without a shared filesystem is not supported. The login needs
permission to back up the database, and the SQL Server service needs write
access to the configured directory.
For an Availability Group, configure its listener as the single host rather
than listing individual nodes. SQLCMD variants do not implement multi-subnet
behavior consistently, so resticctl does not currently expose that option.

`pg_dump` provides a transactionally consistent view of one PostgreSQL
database, but globals are dumped separately and are not atomic with it.
Selected PostgreSQL table patterns might not include dependent objects needed
for an independent restore. MongoDB `collection` and `exclude_collections`
cannot be combined with `--oplog` or other selection arguments. Configure
separately named MongoDB entries for separate included collections so each dump
has an explicit artifact and consistency boundary. Partial dumps include a
sibling `databases/<name>.selection.json` manifest when selection is configured
through these first-class fields. The manifest records the provider, database,
and configured selection.

`mongodump` consistency depends on deployment topology: use `--oplog` for a
replica set when a point-in-time dump is required, and consult MongoDB's
requirements and restrictions for sharded clusters. `resticctl` does not
coordinate application writes or transactions across multiple databases.
MySQL/MariaDB dumps always use `--single-transaction`, which gives a consistent
snapshot for transactional tables such as InnoDB without blocking writers.
Non-transactional tables such as MyISAM are not made transactionally consistent;
quiesce writes or arrange the required server-side locks before running the
backup. SQL Server produces a full native database backup, not a table-level
export. A dump is not atomic with separately configured databases.

## Direct restic commands

Use `run` when a Restic command or flag does not have a dedicated resticctl
wrapper. Arguments are passed as an argument vector, preserving their exact
boundaries:

```sh
resticctl run <profile> tag --add old-tag new-tag
resticctl run <profile> unlock --remove-all
resticctl run <profile> mount /mnt/backup
resticctl run <profile> rewrite --dry-run
```

Supported commands are `backup`, `cache`, `cat`, `check`, `copy`, `diff`,
`dump`, `features`, `find`, `forget`, `generate`, `init`, `key`, `list`, `ls`,
`migrate`, `mount`, `options`, `prune`, `rebuild-index`, `recover`, `repair`,
`restore`, `rewrite`, `self-update`, `snapshots`, `stats`, `tag`, `unlock`, and
`version`. Persistent sections may also target `key add`, `key list`, `key
passwd`, `key remove`, `repair index`, `repair packs`, and `repair snapshots`.
The explicit catalog prevents misspelled commands from being silently passed
through; supporting a new Restic command requires adding it to the catalog.
New flags need no resticctl change and can be placed in a command section or on
the `run` command line.

Repository and password-source options, including attached short forms such as
`-r/path` and `-p/path`, are reserved and cannot be passed through; resticctl
supplies them securely. Arguments after `--` are treated as positional values.
To see version-matched help, run `resticctl run <profile> <restic-command>
--help`. Because `run` stops interpreting flags at the pass-through boundary,
put global resticctl flags before `run`, for example `resticctl --config-dir
/etc/resticctl run home mount --help`.

## Support

For restic commands, repositories, and storage backends, see the [restic
documentation](https://restic.readthedocs.io/). For a resticctl bug or feature
request, open an issue in this repository.

## Development

Use Go 1.25 or newer. Run the checks from the repository root:

```sh
go test ./...
go vet ./...
```

The regular test suite uses fake runners and temporary local databases. To run
the end-to-end test against an actual temporary restic repository:

```sh
RESTIC_INTEGRATION=1 go test ./internal/app -run TestRealRestic -v
```

Build a development binary with:

```sh
go build -o resticctl ./cmd/resticctl
```

Development builds report the version as `dev`. Release builds can inject a
version at link time:

```sh
go build -ldflags "-X main.version=v0.1.0" -o resticctl ./cmd/resticctl
```

When installed from a tagged Go module version, `resticctl` also reads the
version from Go build metadata.
