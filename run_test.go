package backup_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/eventtest"
	"go.laravel.com/process"
	"go.laravel.com/processtest"

	"github.com/crenspire/laravel-go-backup"
)

func TestRunStoresDatabasesAndFilesOnEveryDisk(t *testing.T) {
	dir := files(t, map[string]string{
		"invoices/1.pdf":     "invoice 1",
		"invoices/2.pdf":     "invoice 2",
		"invoices/notes.txt": "notes",
		"logs/laravel.log":   "log",
		"cache/views/a.html": "cached",
		"avatars/taylor.png": "png",
		"avatars/.gitignore": "*",
	})
	client := newApp(t, map[string]string{
		"BACKUP_DATABASES": "default,pg,mysql",
		"BACKUP_PATHS":     filepath.Join(dir, "invoices") + "," + filepath.Join(dir, "avatars") + "," + filepath.Join(dir, "logs"),
		"BACKUP_EXCLUDE":   "*.log,.gitignore",
	})
	ctx := client.Context()
	_, err := db.Exec(ctx, "create table notes (id integer primary key, body text)")
	must(t, err)
	_, err = db.Exec(ctx, "insert into notes (body) values (?)", "Remember the milk")
	must(t, err)

	processes := processtest.New(client).
		Respond("pg_dump *", processtest.Result{Output: "-- PostgreSQL dump\ncreate table orders ();\n"}).
		Respond("mysqldump *", processtest.Result{Output: "-- MySQL dump\n"}).
		PreventStrayProcesses()
	dispatched := eventtest.New(client)

	client.Command("backup:run").
		AssertSuccessful().
		AssertErrorOutputContains("Stored the backup on the backups disk at shop/2026-12-15-12-00-00.zip")

	for _, disk := range []string{"backups", "offsite"} {
		client.Disk(disk).AssertExists("shop/2026-12-15-12-00-00.zip")
	}
	found := entries(t, read(t, ctx, "backups", "shop/2026-12-15-12-00-00.zip"))

	want := []string{
		"db-dumps/default.sqlite",
		"db-dumps/mysql.sql",
		"db-dumps/pg.sql",
		strings.TrimPrefix(filepath.ToSlash(filepath.Join(dir, "avatars/taylor.png")), "/"),
		strings.TrimPrefix(filepath.ToSlash(filepath.Join(dir, "invoices/1.pdf")), "/"),
		strings.TrimPrefix(filepath.ToSlash(filepath.Join(dir, "invoices/2.pdf")), "/"),
		strings.TrimPrefix(filepath.ToSlash(filepath.Join(dir, "invoices/notes.txt")), "/"),
	}
	slices.Sort(want)
	if got := names(found); !slices.Equal(got, want) {
		t.Fatalf("got entries %v, want %v", got, want)
	}
	equal(t, "pg.sql", found["db-dumps/pg.sql"], "-- PostgreSQL dump\ncreate table orders ();\n")
	equal(t, "mysql.sql", found["db-dumps/mysql.sql"], "-- MySQL dump\n")
	if !strings.HasPrefix(found["db-dumps/default.sqlite"], "SQLite format 3\x00") ||
		!strings.Contains(found["db-dumps/default.sqlite"], "Remember the milk") {
		t.Errorf("default.sqlite isn't a copy of the database")
	}

	// Passwords go through the environment, never the arguments.
	processes.AssertRan("pg_dump --dbname=shop --host=db.internal --port=5433 --username=backup --no-password")
	processes.AssertRanWhere(func(cmd *process.Command) bool {
		return cmd.Program == "pg_dump" && cmd.Env["PGPASSWORD"] == "s3cret" && cmd.Env["PGSSLMODE"] == "require"
	})
	processes.AssertRanWhere(func(cmd *process.Command) bool {
		return cmd.Program == "mysqldump" &&
			cmd.Env["MYSQL_PWD"] == "my@pass" &&
			slices.Contains(cmd.Args, "--user=root") &&
			slices.Contains(cmd.Args, "--host=mysql.internal") &&
			slices.Contains(cmd.Args, "--port=3307") &&
			cmd.Args[len(cmd.Args)-1] == "legacy" &&
			!strings.Contains(cmd.String(), "my@pass")
	})

	dispatched.AssertDispatchedTimes[backup.BackupSucceeded](2)
	dispatched.AssertDispatched(func(e backup.BackupSucceeded) bool {
		return e.Disk == "offsite" && e.Path == "shop/2026-12-15-12-00-00.zip" && e.Size > 0
	})
	dispatched.AssertNotDispatched[backup.BackupFailed]()
}

func TestRunWithGlobsAndOnlyFiles(t *testing.T) {
	dir := files(t, map[string]string{
		"storage/app/a/report.pdf":   "a",
		"storage/app/b/c/report.pdf": "b",
		"storage/app/b/photo.jpg":    "c",
	})
	client := newApp(t, map[string]string{
		"BACKUP_PATHS": filepath.Join(dir, "storage/app/**/*.pdf"),
	})
	processes := processtest.New(client)

	result, err := backup.From(client.Context()).Run(client.Context(), backup.RunOptions{OnlyFiles: true, Disks: []string{"offsite"}})
	must(t, err)

	equal(t, "files", result.Files, 2)
	equal(t, "databases", len(result.Databases), 0)
	if !slices.Equal(result.Stored, []string{"offsite"}) {
		t.Errorf("got stored on %v, want offsite", result.Stored)
	}
	client.Disk("backups").AssertMissing(result.Path)
	found := entries(t, read(t, client.Context(), "offsite", result.Path))
	equal(t, "entries", len(found), 2)
	processes.AssertNothingRan()
}

func TestAFailedDumpFailsTheBackup(t *testing.T) {
	client := newApp(t, map[string]string{"BACKUP_DATABASES": "pg"})
	processes := processtest.New(client).
		Respond("pg_dump *", processtest.Result{ErrorOutput: "pg_dump: error: connection refused\n", ExitCode: 1})
	dispatched := eventtest.New(client)

	client.Command("backup:run").AssertFailed().AssertErrorOutputContains("pg_dump failed")

	processes.AssertRanTimes("pg_dump --dbname=shop --host=db.internal --port=5433 --username=backup --no-password", 1)
	dispatched.AssertDispatched(func(e backup.BackupFailed) bool {
		return e.Disk == "" && strings.Contains(e.Error, "pg_dump")
	})
	dispatched.AssertNotDispatched[backup.BackupSucceeded]()
	backups, err := backup.From(client.Context()).ListDisk(client.Context(), "backups")
	must(t, err)
	equal(t, "backups", len(backups), 0)
}

func TestEncryptedBackupsDecrypt(t *testing.T) {
	client := newApp(t, map[string]string{"BACKUP_ENCRYPTION_KEY": testKey})
	ctx := client.Context()

	client.Command("backup:run").AssertSuccessful()

	stored := newest(t, ctx, "backups")
	equal(t, "path", stored.Path, "shop/2026-12-15-12-00-00.zip.enc")
	equal(t, "encrypted", stored.Encrypted, true)
	encrypted := read(t, ctx, "backups", stored.Path)
	if bytes.HasPrefix(encrypted, []byte("PK")) {
		t.Fatal("the backup is a plain zip file")
	}

	key, err := backup.ParseKey(testKey)
	must(t, err)
	var plain bytes.Buffer
	must(t, backup.Decrypt(&plain, bytes.NewReader(encrypted), key))
	if _, ok := entries(t, plain.Bytes())["db-dumps/default.sqlite"]; !ok {
		t.Fatal("the decrypted archive has no database dump")
	}

	wrong, err := backup.ParseKey("base64:ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=")
	must(t, err)
	if err := backup.Decrypt(&bytes.Buffer{}, bytes.NewReader(encrypted), wrong); !errors.Is(err, backup.ErrDecrypt) {
		t.Fatalf("got %v with the wrong key, want ErrDecrypt", err)
	}

	destination := filepath.Join(t.TempDir(), "restore.zip")
	client.Command("backup:decrypt --disk=backups " + stored.Path + " " + destination).AssertSuccessful()
	restored := entries(t, readFile(t, destination))
	if _, ok := restored["db-dumps/default.sqlite"]; !ok {
		t.Fatal("backup:decrypt wrote an archive without the database dump")
	}
	client.Command("backup:decrypt --disk=backups " + stored.Path + " " + destination).
		AssertFailed().
		AssertErrorOutputContains("pass --force")
}

func TestDecryptNeedsAKey(t *testing.T) {
	client := newApp(t, nil)

	client.Command("backup:decrypt some.zip.enc").AssertFailed().AssertErrorOutputContains("BACKUP_ENCRYPTION_KEY")
}
