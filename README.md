# Backup

<!-- crenspire:header -->
[![Go Reference](https://pkg.go.dev/badge/github.com/crenspire/laravel-go-backup.svg)](https://pkg.go.dev/github.com/crenspire/laravel-go-backup) ![Laravel Go 0.3](https://img.shields.io/badge/Laravel%20Go-0.3-ff2d20) ![Go 1.27+](https://img.shields.io/badge/go-1.27%2B-00add8) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Also available for Laravel Rust: [crenspire/laravel-rust-backup](https://github.com/crenspire/laravel-rust-backup).

<!-- crenspire:docs -->
**Documentation:** [crenspire.github.io/laravel-go-backup](https://crenspire.github.io/laravel-go-backup/)

Back up the databases and files of your [Laravel Go](https://laravel.com/go) application to one or more storage disks, in the spirit of `spatie/laravel-backup`.

> [!NOTE]
> Laravel Go is in beta (0.x). This package targets `go.laravel.com` v0.3 and may need changes when the framework releases breaking changes.

- [Installation](#installation)
- [Configuration](#configuration)
- [Making backups](#making-backups)
    - [Databases](#databases)
    - [Files](#files)
    - [Encryption](#encryption)
- [Listing backups](#listing-backups)
- [Cleaning up old backups](#cleaning-up-old-backups)
- [Monitoring backups](#monitoring-backups)
- [Events and notifications](#events-and-notifications)
- [Scheduling](#scheduling)
- [Testing](#testing)
- [Roadmap](#roadmap)

## Installation

```shell
go get github.com/crenspire/laravel-go-backup
```

List the package in `bootstrap/app.go`:

```go
import "github.com/crenspire/laravel-go-backup"

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			backup.New(),
		},
		// ...
	}
}
```

Run `go mod tidy` after adding the package. The package has no tables and no migrations.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `BACKUP_NAME` | `APP_NAME` | Directory the backups are stored in on each disk |
| `BACKUP_DISKS` | `local` | Disks each backup is copied to, separated by commas |
| `BACKUP_DATABASES` | `default` when `DATABASE_URL` is set | Connections to dump: `default`, or names from `config.Database.Connections` |
| `BACKUP_PATHS` | none | Files, directories, or globs to back up, relative to the base path or absolute |
| `BACKUP_EXCLUDE` | none | Globs of files and directories to leave out |
| `BACKUP_TEMP_DIR` | the system's temporary directory | Where the archive and dumps are written before upload |
| `BACKUP_DUMP_TIMEOUT` | `3600` | Time limit of each database dump in seconds (`0` for none) |
| `BACKUP_ENCRYPTION_KEY` | none | Encrypts each backup with AES-256-GCM: 32 characters, or `base64:` and the base64 of 32 bytes |
| `BACKUP_KEEP_ALL_DAYS` | `7` | Keep every backup for this many days |
| `BACKUP_KEEP_DAILY_DAYS` | `16` | Then keep one backup a day for this many days |
| `BACKUP_KEEP_WEEKLY_WEEKS` | `8` | Then one a week for this many weeks |
| `BACKUP_KEEP_MONTHLY_MONTHS` | `4` | Then one a month for this many months |
| `BACKUP_MAX_STORAGE_MB` | `5000` | Then delete the oldest backups while they use more (`0` for no limit) |
| `BACKUP_MONITOR_MAX_AGE_DAYS` | `1` | `backup:monitor` fails when the newest backup is older |
| `BACKUP_MONITOR_MAX_STORAGE_MB` | `5000` | `backup:monitor` fails when the backups use more (`0` turns it off) |
| `BACKUP_NOTIFY_MAIL` | none | Addresses told about failures, separated by commas |
| `BACKUP_NOTIFY_SLACK_WEBHOOK` | none | Slack incoming webhook told about failures |
| `BACKUP_NOTIFY_SUCCESS` | `false` | Also notify about successful backups and cleanups |
| `BACKUP_SCHEDULE_RUN` / `BACKUP_RUN_AT` | `false` / `01:30` | Run `backup:run` daily |
| `BACKUP_SCHEDULE_CLEAN` / `BACKUP_CLEAN_AT` | `false` / `01:00` | Run `backup:clean` daily |
| `BACKUP_SCHEDULE_MONITOR` / `BACKUP_MONITOR_AT` | `false` / `03:00` | Run `backup:monitor` daily |

The application refuses to start when a setting can't work, such as a disk or connection that doesn't exist, or a key that isn't 32 bytes.

Set anything in code by passing a function to `backup.New`:

```go
backup.New(func(cfg *backup.Config) {
	cfg.Exclude = append(cfg.Exclude, "storage/framework/**")
	cfg.Strategy = MyStrategy{}
})
```

## Making backups

```shell
laravel backup:run
laravel backup:run --only-db
laravel backup:run --only-files --disk=s3
```

Each backup is a zip archive stored at `<BACKUP_NAME>/<timestamp>.zip` (for example `Shop/2026-12-15-01-30-00.zip`, in UTC) on every disk. The archive is written to a temporary file and streamed to each disk, so large backups never sit in memory. From code, call `backup.From(ctx).Run(ctx, backup.RunOptions{})`.

### Databases

Database dumps are stored in the archive's `db-dumps` directory, named after the connection:

- **PostgreSQL** is dumped with `pg_dump` and **MySQL/MariaDB** with `mysqldump`, run through Laravel's process runner, so both must be installed on the server. The password reaches them through `PGPASSWORD` and `MYSQL_PWD`, never their arguments. A connection's `Password` callback (such as an RDS IAM token) is used when it is set. `sslmode` is passed on as `PGSSLMODE`.
- **SQLite** is copied with `VACUUM INTO`, a consistent snapshot even while other connections write.

### Files

`BACKUP_PATHS` lists files, directories, and globs. In a glob, `*` matches within one directory and `**` matches any number of directories (`storage/app/**/*.pdf`). In `BACKUP_EXCLUDE`, a glob without a slash, such as `*.log` or `node_modules`, matches a name at any depth; a glob with a slash matches the path relative to the base path, or the absolute path when it starts with `/`. Files are stored under their path relative to the base path. Symbolic links are skipped.

### Encryption

Zip's own encryption isn't used. Instead, when `BACKUP_ENCRYPTION_KEY` is set, the whole archive is encrypted with AES-256-GCM in 64 KiB chunks and stored as `<timestamp>.zip.enc`. Generate a key with:

```shell
echo "base64:$(openssl rand -base64 32)"
```

Keep a copy of the key outside your backups. To restore, download the backup and decrypt it, or decrypt it straight from a disk:

```shell
laravel backup:decrypt ~/Downloads/2026-12-15-01-30-00.zip.enc
laravel backup:decrypt --disk=s3 Shop/2026-12-15-01-30-00.zip.enc restore.zip
```

The format is shared with the Rust crate `crenspire-backup`, so either can decrypt the other's backups. In code, use `backup.Decrypt(dst, src, key)` and `backup.NewEncryptWriter(w, key)`.

## Listing backups

```shell
laravel backup:list
laravel backup:list --all
```

## Cleaning up old backups

`backup:clean` deletes the backups that the retention settings don't keep, disk by disk. It never deletes the newest backup, and leaves files in the backup directory alone unless their names are backups'. Replace the strategy with your own by implementing `backup.Strategy`.

## Monitoring backups

`backup:monitor` checks each disk: it is unhealthy when it can't be read, holds no backups, its newest backup is older than `BACKUP_MONITOR_MAX_AGE_DAYS`, or the backups use more than `BACKUP_MONITOR_MAX_STORAGE_MB`. The command exits with status 1 when a disk is unhealthy.

## Events and notifications

The package dispatches `backup.BackupSucceeded` and `backup.CleanupSucceeded` for each disk, `backup.BackupFailed` and `backup.CleanupFailed` when something goes wrong, and `backup.Unhealthy` for each unhealthy disk. Listen for them as for any event:

```go
laravel.Listen(func(ctx context.Context, e backup.BackupFailed) error {
	// Page someone...
	return nil
})
```

When `BACKUP_NOTIFY_MAIL` or `BACKUP_NOTIFY_SLACK_WEBHOOK` is set, failures and unhealthy disks also send a `backup.Notification` as an on-demand notification (and successes too with `BACKUP_NOTIFY_SUCCESS`).

## Scheduling

Turn on `BACKUP_SCHEDULE_CLEAN`, `BACKUP_SCHEDULE_RUN`, and `BACKUP_SCHEDULE_MONITOR` to run the commands daily on your application's scheduler. To schedule them yourself, leave those off and add, for example, `s.Command("backup:run").DailyAt("04:00")` to your schedule.

## Testing

The package's tests use SQLite, faked disks, and a process fake that stands in for `pg_dump` and `mysqldump`:

```shell
go mod tidy
go test ./...
```

In your own tests, fake the disks with `laraveltest.FakeDisk` and the dump programs with `processtest.New`, then run `client.Command("backup:run")`.

## Roadmap

- Restoring a backup (`backup:restore`).
- Per-table include and exclude lists for database dumps, and compressed dumps.
- MySQL TLS options from the connection URL.
- A yearly retention period.

## More packages

This package is one of crenspire's community packages for Laravel Go. See them all at [github.com/crenspire](https://github.com/crenspire).

## License

MIT. See [LICENSE](LICENSE).
