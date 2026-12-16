package backup

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/number"
	"go.laravel.com/storage"
)

// RunCommand makes a backup. It is backup:run:
//
//	laravel backup:run
//	laravel backup:run --only-db --disk=s3
type RunCommand struct {
	backup    *Backup
	onlyDB    bool
	onlyFiles bool
	disks     string
}

// Name returns backup:run.
func (*RunCommand) Name() string { return "backup:run" }

// Description returns the command's summary.
func (*RunCommand) Description() string {
	return "Back up the databases and files to the backup disks"
}

// Flags declares --only-db, --only-files, and --disk.
func (c *RunCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.onlyDB, "only-db", false, "Back up only the databases")
	flags.BoolVar(&c.onlyFiles, "only-files", false, "Back up only the files")
	flags.StringVar(&c.disks, "disk", "", "Store the backup on these `disks`, separated by commas, instead of BACKUP_DISKS")
}

// Run makes the backup.
func (c *RunCommand) Run(ctx context.Context, cmd *console.Console) error {
	if c.onlyDB && c.onlyFiles {
		return console.Usagef("pass --only-db or --only-files, not both")
	}
	options := RunOptions{OnlyDatabases: c.onlyDB, OnlyFiles: c.onlyFiles}
	for _, disk := range strings.Split(c.disks, ",") {
		if disk = strings.TrimSpace(disk); disk != "" {
			options.Disks = append(options.Disks, disk)
		}
	}

	cmd.Info("Starting the backup...")
	result, err := c.backup.Run(ctx, options)
	for _, disk := range result.Stored {
		cmd.Successf("Stored the backup on the %s disk at %s (%s).", disk, result.Path, number.FileSize(result.Size))
	}
	if err != nil {
		return err
	}
	cmd.Successf("The backup holds %d database dumps and %d files, and took %s.",
		len(result.Databases), result.Files, result.Duration.Round(time.Millisecond))

	return nil
}

// ListCommand lists the backups on each disk. It is backup:list:
//
//	laravel backup:list
//	laravel backup:list --all
type ListCommand struct {
	backup *Backup
	all    bool
}

// Name returns backup:list.
func (*ListCommand) Name() string { return "backup:list" }

// Description returns the command's summary.
func (*ListCommand) Description() string { return "List the backups on each backup disk" }

// Flags declares --all.
func (c *ListCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.all, "all", false, "List every backup instead of a summary of each disk")
}

// Run lists the backups.
func (c *ListCommand) Run(ctx context.Context, cmd *console.Console) error {
	listed := c.backup.List(ctx)
	if c.all {
		var rows [][]string
		for _, disk := range listed {
			if disk.Err != nil {
				rows = append(rows, []string{disk.Disk, cmd.Paint(console.Error, "Unreachable: "+disk.Err.Error()), "", ""})
				continue
			}
			for _, backup := range disk.Backups {
				rows = append(rows, []string{disk.Disk, backup.Path, date.ForHumans(ctx, backup.Date), number.FileSize(backup.Size)})
			}
		}
		cmd.Table([]string{"Disk", "Backup", "Age", "Size"}, rows)

		return nil
	}

	rows := make([][]string, 0, len(listed))
	for _, disk := range listed {
		if disk.Err != nil {
			rows = append(rows, []string{disk.Disk, cmd.Paint(console.Error, "No"), "", "", ""})
			continue
		}
		newest := "None"
		if backup, ok := disk.Newest(); ok {
			newest = date.ForHumans(ctx, backup.Date)
		}
		rows = append(rows, []string{disk.Disk, "Yes", strconv.Itoa(len(disk.Backups)), newest, number.FileSize(disk.Size())})
	}
	cmd.Table([]string{"Disk", "Reachable", "Backups", "Newest", "Used storage"}, rows)

	return nil
}

// CleanCommand deletes the old backups that the retention strategy doesn't
// keep. It is backup:clean.
type CleanCommand struct {
	backup *Backup
}

// Name returns backup:clean.
func (*CleanCommand) Name() string { return "backup:clean" }

// Description returns the command's summary.
func (*CleanCommand) Description() string {
	return "Delete the old backups that the retention settings don't keep"
}

// Run cleans every disk.
func (c *CleanCommand) Run(ctx context.Context, cmd *console.Console) error {
	results, err := c.backup.Clean(ctx)
	for _, result := range results {
		if result.Err != nil {
			continue
		}
		for _, deleted := range result.Deleted {
			cmd.Verbosef("Deleted %s from the %s disk.", deleted.Path, result.Disk)
		}
		cmd.Successf("Deleted %d backups from the %s disk; %d are left.", len(result.Deleted), result.Disk, len(result.Kept))
	}

	return err
}

// MonitorCommand checks that each disk has a recent backup and that the
// backups don't use too much storage. It is backup:monitor, and exits with
// status 1 when a disk is unhealthy.
type MonitorCommand struct {
	backup *Backup
}

// Name returns backup:monitor.
func (*MonitorCommand) Name() string { return "backup:monitor" }

// Description returns the command's summary.
func (*MonitorCommand) Description() string {
	return "Check that the backups are recent and don't use too much storage"
}

// Run checks every disk.
func (c *MonitorCommand) Run(ctx context.Context, cmd *console.Console) error {
	unhealthy := 0
	for _, health := range c.backup.Monitor(ctx) {
		if health.Healthy() {
			cmd.Successf("The backups on the %s disk are healthy.", health.Disk)
			continue
		}
		unhealthy++
		cmd.Errorf("The backups on the %s disk are unhealthy:\n%s", health.Disk, strings.Join(health.Problems, "\n"))
	}
	if unhealthy > 0 {
		return console.Exit(1)
	}

	return nil
}

// DecryptCommand decrypts an encrypted backup with BACKUP_ENCRYPTION_KEY. It
// is backup:decrypt:
//
//	laravel backup:decrypt ~/Downloads/2026-12-15-01-30-00.zip.enc
//	laravel backup:decrypt --disk=s3 Laravel/2026-12-15-01-30-00.zip.enc restore.zip
type DecryptCommand struct {
	backup *Backup
	disk   string
	force  bool
}

// Name returns backup:decrypt.
func (*DecryptCommand) Name() string { return "backup:decrypt" }

// Description returns the command's summary.
func (*DecryptCommand) Description() string {
	return "Decrypt an encrypted backup into a zip file"
}

// Flags declares --disk and --force.
func (c *DecryptCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&c.disk, "disk", "", "Read the backup from this `disk` instead of a local file")
	flags.BoolVar(&c.force, "force", false, "Replace the destination file when it exists")
}

// Arguments describes the source and the destination.
func (*DecryptCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "SOURCE", Description: "The encrypted backup: a file, or a path on --disk", Required: true},
		{Name: "DESTINATION", Description: "Where to write the zip file (the source's name without .enc unless given)"},
	}
}

// Run decrypts the backup.
func (c *DecryptCommand) Run(ctx context.Context, cmd *console.Console) error {
	if c.backup.key == nil {
		return errors.New("backup: BACKUP_ENCRYPTION_KEY isn't set, so there is no key to decrypt with")
	}
	if len(cmd.Args) == 0 || len(cmd.Args) > 2 {
		return console.Usagef("pass the encrypted backup, and optionally where to write the zip file")
	}
	source := cmd.Args[0]
	destination := strings.TrimSuffix(filepath.Base(filepath.FromSlash(source)), EncryptedExtension)
	if len(cmd.Args) == 2 {
		destination = cmd.Args[1]
	}
	if destination == filepath.Base(filepath.FromSlash(source)) && c.disk == "" && len(cmd.Args) == 1 {
		return console.Usagef("%s doesn't end in %s: pass where to write the zip file", source, EncryptedExtension)
	}
	if _, err := os.Stat(destination); err == nil && !c.force {
		return fmt.Errorf("backup: %s exists: pass --force to replace it", destination)
	}

	var in io.ReadCloser
	var err error
	if c.disk != "" {
		in, err = storage.Use(c.disk).ReadStream(ctx, source)
	} else {
		in, err = os.Open(source)
	}
	if err != nil {
		return err
	}
	defer in.Close()

	if err := decryptToFile(destination, in, c.backup.key); err != nil {
		return err
	}
	cmd.Successf("Decrypted %s into %s.", source, destination)

	return nil
}

// decryptToFile decrypts src into a temporary file beside destination, and
// renames it into place only once the whole file decrypted, so a wrong key
// or a damaged backup leaves no partial file behind.
func decryptToFile(destination string, src io.Reader, key []byte) (err error) {
	out, err := os.CreateTemp(filepath.Dir(destination), ".backup-decrypt-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(out.Name())
		}
	}()
	if err := Decrypt(out, src, key); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}

	return os.Rename(out.Name(), destination)
}
