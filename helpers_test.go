package backup_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	"github.com/crenspire/laravel-go-backup"
)

// testKey is a valid BACKUP_ENCRYPTION_KEY: base64 of 32 bytes.
const testKey = "base64:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// now is the time the tests start at.
var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// testEnv is the environment of the test application. Tests change it with
// laraveltest.Env.
func testEnv(vars map[string]string) laraveltest.Option {
	env := map[string]string{
		"APP_NAME":         "Shop",
		"DATABASE_URL":     "sqlite::memory:",
		"BACKUP_NAME":      "shop",
		"BACKUP_DISKS":     "backups,offsite",
		"BACKUP_DATABASES": "default",
	}
	maps.Copy(env, vars)

	return laraveltest.Env(env)
}

// configure adds the backup disks and the PostgreSQL and MySQL connections,
// which the tests never connect to: the process fake answers pg_dump and
// mysqldump.
func configure(cfg *config.Config, _ *config.Env) {
	cfg.Filesystems.Disks = maps.Clone(cfg.Filesystems.Disks)
	cfg.Filesystems.Disks["backups"] = config.LocalDisk{Root: "storage/app/backups"}
	cfg.Filesystems.Disks["offsite"] = config.LocalDisk{Root: "storage/app/offsite"}
	cfg.Database.Connections = map[string]config.Connection{
		"pg":    {URL: "postgres://backup:s3cret@db.internal:5433/shop?sslmode=require"},
		"mysql": {URL: "mysql://root:my%40pass@mysql.internal:3307/legacy"},
	}
}

func newApp(t testing.TB, vars map[string]string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	return newAppWith(t, vars, nil, with...)
}

func newAppWith(t testing.TB, vars map[string]string, change func(cfg *backup.Config), with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	var configureFuncs []func(cfg *backup.Config)
	if change != nil {
		configureFuncs = append(configureFuncs, change)
	}
	with = append([]laraveltest.Option{
		testEnv(vars),
		laraveltest.FakeDisk("backups", "offsite"),
	}, with...)

	client := laraveltest.New(t, laravel.Options{
		Drivers:   []db.Driver{sqlite.Driver, postgres.Driver, mysql.Driver},
		Configure: configure,
		Packages:  []laravel.Package{backup.New(configureFuncs...)},
	}, with...)
	client.TravelTo(now)

	return client
}

// files creates files below a new temporary directory and returns it.
func files(t testing.TB, contents map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	for name, content := range contents {
		path := filepath.Join(dir, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must(t, os.WriteFile(path, []byte(content), 0o644))
	}

	return dir
}

// newest returns the newest backup on disk.
func newest(t testing.TB, ctx context.Context, disk string) backup.File {
	t.Helper()

	backups, err := backup.From(ctx).ListDisk(ctx, disk)
	must(t, err)
	if len(backups) == 0 {
		t.Fatalf("there are no backups on the %s disk", disk)
	}

	return backups[0]
}

// read returns the contents of a file on a disk.
func read(t testing.TB, ctx context.Context, disk, path string) []byte {
	t.Helper()

	file, err := storage.Use(disk).ReadStream(ctx, path)
	must(t, err)
	defer file.Close()
	contents, err := io.ReadAll(file)
	must(t, err)

	return contents
}

// entries returns the contents of each file in a zip archive.
func entries(t testing.TB, archive []byte) map[string]string {
	t.Helper()

	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	must(t, err)
	found := map[string]string{}
	for _, file := range reader.File {
		r, err := file.Open()
		must(t, err)
		contents, err := io.ReadAll(r)
		must(t, err)
		must(t, r.Close())
		found[file.Name] = string(contents)
	}

	return found
}

// readFile returns the contents of a local file.
func readFile(t testing.TB, path string) []byte {
	t.Helper()

	contents, err := os.ReadFile(path)
	must(t, err)

	return contents
}

func names(found map[string]string) []string {
	return slices.Sorted(maps.Keys(found))
}

// put stores an empty backup file on a disk.
func put(t testing.TB, ctx context.Context, disk string, paths ...string) {
	t.Helper()

	for _, path := range paths {
		must(t, storage.Use(disk).Put(ctx, path, []byte("zip")))
	}
}

func must(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t testing.TB, what string, got, want T) {
	t.Helper()

	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}
