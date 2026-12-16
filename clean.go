package backup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/storage"
)

// CleanResult is what [Backup.Clean] did on one disk.
type CleanResult struct {
	// Disk is the disk's name.
	Disk string
	// Deleted are the backups that were deleted, oldest first.
	Deleted []File
	// Kept are the backups that are left, newest first.
	Kept []File
	// Err is why the disk couldn't be cleaned, or nil.
	Err error
}

// Clean deletes the backups on every disk that Config.Strategy doesn't
// keep. It dispatches [CleanupSucceeded] or [CleanupFailed] for each disk,
// and returns an error if any disk couldn't be cleaned.
func (b *Backup) Clean(ctx context.Context) ([]CleanResult, error) {
	now := date.Now(ctx)
	var results []CleanResult
	var errs []error
	for _, disk := range b.cfg.Disks {
		result := b.cleanDisk(ctx, disk, now)
		results = append(results, result)
		if result.Err != nil {
			errs = append(errs, result.Err)
			b.emit(ctx, CleanupFailed{Name: b.cfg.Name, Disk: disk, Error: result.Err.Error()})
			continue
		}
		paths := make([]string, len(result.Deleted))
		for i, backup := range result.Deleted {
			paths[i] = backup.Path
		}
		var size int64
		for _, backup := range result.Kept {
			size += backup.Size
		}
		b.emit(ctx, CleanupSucceeded{Name: b.cfg.Name, Disk: disk, Deleted: paths, Kept: len(result.Kept), Size: size})
	}

	return results, errors.Join(errs...)
}

// cleanDisk deletes the backups on disk that the strategy doesn't keep.
func (b *Backup) cleanDisk(ctx context.Context, disk string, now time.Time) CleanResult {
	result := CleanResult{Disk: disk}
	backups, err := b.ListDisk(ctx, disk)
	if err != nil {
		result.Err = fmt.Errorf("backup: listing the backups on the %s disk: %w", disk, err)
		return result
	}
	remove := b.cfg.Strategy.Delete(now, backups)
	if len(backups) > 0 {
		// Whatever the strategy says, the newest backup stays.
		remove = slices.DeleteFunc(slices.Clone(remove), func(f File) bool { return f.Path == backups[0].Path })
	}
	gone := map[string]bool{}
	store := storage.Use(disk)
	for _, backup := range remove {
		if err := store.Delete(ctx, backup.Path); err != nil {
			result.Err = fmt.Errorf("backup: deleting %s from the %s disk: %w", backup.Path, disk, err)
			break
		}
		gone[backup.Path] = true
		result.Deleted = append(result.Deleted, backup)
	}
	for _, backup := range backups {
		if !gone[backup.Path] {
			result.Kept = append(result.Kept, backup)
		}
	}

	return result
}
