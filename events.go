package backup

import "time"

// BackupSucceeded is dispatched for each disk a backup was stored on.
type BackupSucceeded struct {
	// Name is the backup name, BACKUP_NAME.
	Name string
	// Disk is the disk the backup was stored on.
	Disk string
	// Path is the backup's path on the disk.
	Path string
	// Size is the backup's size in bytes.
	Size int64
	// Duration is how long making the backup took.
	Duration time.Duration
}

// BackupFailed is dispatched when a backup can't be made, with Disk empty,
// or can't be stored on a disk, with Disk naming it.
type BackupFailed struct {
	// Name is the backup name, BACKUP_NAME.
	Name string
	// Disk is the disk the backup couldn't be stored on, or empty when the
	// backup couldn't be made.
	Disk string
	// Error describes what went wrong.
	Error string
}

// CleanupSucceeded is dispatched for each disk that backup:clean cleaned.
type CleanupSucceeded struct {
	// Name is the backup name, BACKUP_NAME.
	Name string
	// Disk is the disk that was cleaned.
	Disk string
	// Deleted are the paths of the backups that were deleted.
	Deleted []string
	// Kept is how many backups are left.
	Kept int
	// Size is the total size in bytes of the backups that are left.
	Size int64
}

// CleanupFailed is dispatched for each disk that backup:clean couldn't
// clean.
type CleanupFailed struct {
	// Name is the backup name, BACKUP_NAME.
	Name string
	// Disk is the disk that couldn't be cleaned.
	Disk string
	// Error describes what went wrong.
	Error string
}

// Unhealthy is dispatched by backup:monitor for each disk whose backups are
// missing, too old, or too large, or that can't be read.
type Unhealthy struct {
	// Name is the backup name, BACKUP_NAME.
	Name string
	// Disk is the unhealthy disk.
	Disk string
	// Problems describe what is wrong, one sentence each.
	Problems []string
}
