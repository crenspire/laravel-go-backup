package backup

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/storage"
)

// RunOptions change what one backup holds and where it goes.
type RunOptions struct {
	// OnlyDatabases leaves the files out of the backup.
	OnlyDatabases bool
	// OnlyFiles leaves the database dumps out of the backup.
	OnlyFiles bool
	// Disks store the backup instead of Config.Disks.
	Disks []string
}

// Result describes a backup that [Backup.Run] made.
type Result struct {
	// Path is the backup's path on each disk, such as
	// Laravel/2026-12-15-01-30-00.zip.
	Path string
	// Size is the backup's size in bytes.
	Size int64
	// Stored are the disks the backup was stored on.
	Stored []string
	// Failed are the disks the backup couldn't be stored on, and why.
	Failed map[string]error
	// Databases are the connections whose dumps the backup holds.
	Databases []string
	// Files is how many files the backup holds besides the dumps.
	Files int
	// Duration is how long the backup took.
	Duration time.Duration
}

// Run makes a backup and stores it on every disk. It dispatches
// [BackupSucceeded] for each disk the backup was stored on and
// [BackupFailed] for each disk it wasn't, or once when the backup couldn't
// be made, and returns an error unless every disk stored it.
func (b *Backup) Run(ctx context.Context, options RunOptions) (Result, error) {
	started := time.Now()
	result := Result{Path: b.backupPath(date.Now(ctx)), Failed: map[string]error{}}

	disks := b.cfg.Disks
	if len(options.Disks) > 0 {
		disks = options.Disks
	}
	if options.OnlyDatabases && options.OnlyFiles {
		return result, errors.New("backup: a backup can't hold only databases and only files")
	}
	for _, disk := range disks {
		if _, ok := config.From(ctx).Filesystems.Disks[disk]; !ok {
			return result, fmt.Errorf("backup: there's no disk named %q in config.Filesystems.Disks", disk)
		}
	}

	archive, cleanup, err := b.makeArchive(ctx, options, &result)
	defer cleanup()
	if err != nil {
		b.emit(ctx, BackupFailed{Name: b.cfg.Name, Error: err.Error()})
		return result, err
	}

	var errs []error
	for _, disk := range disks {
		err := upload(ctx, archive, disk, result.Path)
		result.Duration = time.Since(started)
		if err != nil {
			err = fmt.Errorf("backup: storing the backup on the %s disk: %w", disk, err)
			result.Failed[disk] = err
			errs = append(errs, err)
			b.emit(ctx, BackupFailed{Name: b.cfg.Name, Disk: disk, Error: err.Error()})
			continue
		}
		result.Stored = append(result.Stored, disk)
		b.emit(ctx, BackupSucceeded{Name: b.cfg.Name, Disk: disk, Path: result.Path, Size: result.Size, Duration: result.Duration})
	}

	return result, errors.Join(errs...)
}

// upload copies the archive to path on disk.
func upload(ctx context.Context, archive, disk, path string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()

	return storage.Use(disk).WriteStream(ctx, path, file)
}

// makeArchive writes the backup's archive to a temporary file and returns
// its path, and a function that removes the temporary files.
func (b *Backup) makeArchive(ctx context.Context, options RunOptions, result *Result) (string, func(), error) {
	parent := b.cfg.TempDir
	if parent != "" && !filepath.IsAbs(parent) {
		parent = filepath.Join(b.basePath, parent)
	}
	if parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", func() {}, fmt.Errorf("backup: creating the temporary directory %s: %w", parent, err)
		}
	}
	dir, err := os.MkdirTemp(parent, "backup-")
	if err != nil {
		return "", func() {}, fmt.Errorf("backup: creating a temporary directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	// Collect the files before anything is written to the temporary
	// directory, which may be inside a backed up path.
	var files []source
	if !options.OnlyDatabases {
		if files, err = collectFiles(b.basePath, b.cfg.Paths, b.cfg.Exclude); err != nil {
			return "", cleanup, err
		}
		if parent != "" {
			// Leave out what other runs left in the temporary directory.
			files = slices.DeleteFunc(files, func(file source) bool {
				rel, err := filepath.Rel(parent, file.path)
				return err == nil && !strings.HasPrefix(rel, "..")
			})
		}
	}

	var dumps []dump
	if !options.OnlyFiles {
		for _, name := range b.cfg.Databases {
			d, err := b.dumpDatabase(ctx, name, dir)
			if err != nil {
				return "", cleanup, err
			}
			dumps = append(dumps, d)
			result.Databases = append(result.Databases, name)
		}
	}
	if len(files) == 0 && len(dumps) == 0 {
		return "", cleanup, errors.New("backup: there is nothing to back up: no databases were dumped and BACKUP_PATHS selects no files")
	}

	path := filepath.Join(dir, "backup.zip")
	if err := b.writeArchive(path, dumps, files, result); err != nil {
		return "", cleanup, fmt.Errorf("backup: writing the archive: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", cleanup, err
	}
	result.Size = info.Size()

	return path, cleanup, nil
}

// writeArchive writes the zip archive of the dumps and files to path,
// encrypted when the package has an encryption key.
func (b *Backup) writeArchive(path string, dumps []dump, files []source, result *Result) (err error) {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()

	var w io.Writer = out
	var encrypt io.WriteCloser
	if b.key != nil {
		if encrypt, err = NewEncryptWriter(out, b.key); err != nil {
			return err
		}
		w = encrypt
	}

	archive := zip.NewWriter(w)
	for _, d := range dumps {
		if _, err := addFile(archive, d.path, d.entry); err != nil {
			return err
		}
	}
	for _, file := range files {
		added, err := addFile(archive, file.path, file.entry)
		if err != nil {
			return err
		}
		if added {
			result.Files++
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	if encrypt != nil {
		return encrypt.Close()
	}

	return nil
}

// addFile adds the file at path to the archive as entry. A file that was
// deleted since the files were collected is skipped, and addFile reports
// false.
func addFile(archive *zip.Writer, path, entry string) (bool, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return false, err
	}
	header.Name = strings.TrimPrefix(entry, "/")
	header.Method = zip.Deflate
	w, err := archive.CreateHeader(header)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(w, file); err != nil {
		return false, fmt.Errorf("adding %s: %w", path, err)
	}

	return true, nil
}
