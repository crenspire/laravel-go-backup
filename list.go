package backup

import (
	"cmp"
	"context"
	"path"
	"regexp"
	"slices"
	"time"

	"go.laravel.com/storage"
)

// timestampLayout is the layout of a backup's file name, in UTC.
const timestampLayout = "2006-01-02-15-04-05"

// backupName matches the file names of backups: a timestamp, .zip, and .enc
// when the backup is encrypted.
var backupName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2})\.zip(\.enc)?$`)

// File is a backup stored on a disk.
type File struct {
	// Disk is the name of the disk the backup is on.
	Disk string
	// Path is the backup's path on the disk, such as
	// Laravel/2026-12-15-01-30-00.zip.
	Path string
	// Date is when the backup was made, read from its name.
	Date time.Time
	// Size is the backup's size in bytes.
	Size int64
	// Encrypted reports whether the backup is encrypted.
	Encrypted bool
}

// DiskBackups are the backups on one disk.
type DiskBackups struct {
	// Disk is the disk's name.
	Disk string
	// Backups are the disk's backups, newest first.
	Backups []File
	// Err is why the disk's backups couldn't be listed, such as an
	// unreachable bucket.
	Err error
}

// Newest returns the newest backup, and false when there are none.
func (d DiskBackups) Newest() (File, bool) {
	if len(d.Backups) == 0 {
		return File{}, false
	}

	return d.Backups[0], true
}

// Size returns the total size of the backups in bytes.
func (d DiskBackups) Size() int64 {
	var total int64
	for _, backup := range d.Backups {
		total += backup.Size
	}

	return total
}

// backupPath returns the path of a backup made at date.
func (b *Backup) backupPath(date time.Time) string {
	name := date.UTC().Format(timestampLayout) + ".zip"
	if b.key != nil {
		name += EncryptedExtension
	}

	return b.cfg.Name + "/" + name
}

// List returns the backups on every configured disk. A disk that can't be
// read has its Err set rather than failing the whole list.
func (b *Backup) List(ctx context.Context) []DiskBackups {
	all := make([]DiskBackups, 0, len(b.cfg.Disks))
	for _, disk := range b.cfg.Disks {
		backups, err := b.ListDisk(ctx, disk)
		all = append(all, DiskBackups{Disk: disk, Backups: backups, Err: err})
	}

	return all
}

// ListDisk returns the backups on the named disk, newest first. Files in the
// backup directory whose names aren't backups' are ignored.
func (b *Backup) ListDisk(ctx context.Context, disk string) ([]File, error) {
	store := storage.Use(disk)
	var backups []File
	for name, err := range store.Files(ctx, b.cfg.Name) {
		if err != nil {
			return nil, err
		}
		match := backupName.FindStringSubmatch(path.Base(name))
		if match == nil {
			continue
		}
		date, err := time.ParseInLocation(timestampLayout, match[1], time.UTC)
		if err != nil {
			continue
		}
		meta, err := store.Stat(ctx, name)
		if err != nil {
			return nil, err
		}
		backups = append(backups, File{Disk: disk, Path: name, Date: date, Size: meta.Size, Encrypted: match[2] != ""})
	}
	slices.SortFunc(backups, func(a, b File) int {
		return cmp.Or(b.Date.Compare(a.Date), cmp.Compare(b.Path, a.Path))
	})

	return backups, nil
}
