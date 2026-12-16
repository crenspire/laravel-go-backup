// Package backup backs up a Laravel Go application's databases and files to
// one or more storage disks, in the spirit of spatie/laravel-backup.
//
// Each backup is a zip archive holding a dump of every configured database
// and the configured files, stored at <BACKUP_NAME>/<timestamp>.zip on every
// configured disk. Install the package by listing it in
// laravel.Options.Packages:
//
//	Packages: []laravel.Package{
//		backup.New(),
//	},
//
// Then run the commands, or schedule them with BACKUP_SCHEDULE_RUN,
// BACKUP_SCHEDULE_CLEAN, and BACKUP_SCHEDULE_MONITOR:
//
//	laravel backup:run
//	laravel backup:list
//	laravel backup:clean
//	laravel backup:monitor
//
// Code may run the same work with [Backup.Run], [Backup.List],
// [Backup.Clean], and [Backup.Monitor], reaching the package with [From].
package backup

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/schedule"
)

// DefaultConnection names the application's default database in
// Config.Databases, as opposed to a named entry in
// config.Database.Connections.
const DefaultConnection = "default"

// Config is the package's settings.
type Config struct {
	// Name is the directory the backups are stored in on each disk, so one
	// bucket may hold the backups of several applications. BACKUP_NAME sets
	// it, and it is APP_NAME unless set.
	Name string
	// Disks are the storage disks that each backup is copied to.
	// BACKUP_DISKS sets them, separated by commas, and they are local unless
	// set.
	Disks []string
	// Databases are the database connections to dump: "default" for the
	// application's default database, or names from
	// config.Database.Connections. BACKUP_DATABASES sets them, separated by
	// commas. Unless set, they are "default" when the application has a
	// default database, and none otherwise.
	Databases []string
	// Paths are the files and directories to back up, relative to the
	// application's base path or absolute. An entry may be a glob such as
	// storage/app/**/*.pdf. BACKUP_PATHS sets them, separated by commas, and
	// there are none unless set.
	Paths []string
	// Exclude are globs of files and directories to leave out. A glob
	// without a slash, such as *.log or node_modules, matches a name at any
	// depth; a glob with one matches the path relative to the base path, or
	// the absolute path when it starts with /. ** matches any number of
	// directories. BACKUP_EXCLUDE sets them, separated by commas.
	Exclude []string
	// TempDir is the directory the archive and the database dumps are
	// written to before they are uploaded, absolute or relative to the base
	// path. BACKUP_TEMP_DIR sets it, and it is the operating system's
	// temporary directory unless set.
	TempDir string
	// DumpTimeout limits how long each database dump may take.
	// BACKUP_DUMP_TIMEOUT sets it in seconds, and it is 3600 unless set.
	// Zero removes the limit.
	DumpTimeout time.Duration
	// EncryptionKey encrypts each archive with AES-256-GCM when set, and the
	// backup's name ends in .zip.enc. BACKUP_ENCRYPTION_KEY sets it as 32
	// bytes, or as base64:<the base64 of 32 bytes> like APP_KEY. Keep a copy
	// of it somewhere other than the backups: backup:decrypt needs it.
	EncryptionKey string

	// Retention decides which backups backup:clean keeps. The
	// BACKUP_KEEP_* variables and BACKUP_MAX_STORAGE_MB set it.
	Retention Retention
	// Strategy decides which backups backup:clean deletes. Unless set, it
	// is Retention.
	Strategy Strategy

	// MaxAge is how old the newest backup on a disk may be before
	// backup:monitor reports the disk as unhealthy.
	// BACKUP_MONITOR_MAX_AGE_DAYS sets it in days, and it is one day unless
	// set.
	MaxAge time.Duration
	// MaxStorageMB is how many megabytes the backups on a disk may use
	// before backup:monitor reports the disk as unhealthy.
	// BACKUP_MONITOR_MAX_STORAGE_MB sets it, and it is 5000 unless set. Zero
	// turns the check off.
	MaxStorageMB int

	// NotifyMail are the email addresses that are told about failed
	// backups, failed cleanups, and unhealthy disks. BACKUP_NOTIFY_MAIL sets
	// them, separated by commas, and there are none unless set.
	NotifyMail []string
	// NotifySlackWebhook is a Slack incoming webhook URL that is told about
	// the same events. BACKUP_NOTIFY_SLACK_WEBHOOK sets it.
	NotifySlackWebhook string
	// NotifySuccess also notifies about successful backups and cleanups.
	// BACKUP_NOTIFY_SUCCESS sets it, and it is off unless set.
	NotifySuccess bool

	// ScheduleRun runs backup:run every day at RunAt on the application's
	// scheduler. BACKUP_SCHEDULE_RUN sets it, and it is off unless set.
	ScheduleRun bool
	// RunAt is the time of day of the scheduled backup:run, such as 01:30.
	// BACKUP_RUN_AT sets it, and it is 01:30 unless set.
	RunAt string
	// ScheduleClean runs backup:clean every day at CleanAt.
	// BACKUP_SCHEDULE_CLEAN sets it, and it is off unless set.
	ScheduleClean bool
	// CleanAt is the time of day of the scheduled backup:clean.
	// BACKUP_CLEAN_AT sets it, and it is 01:00 unless set.
	CleanAt string
	// ScheduleMonitor runs backup:monitor every day at MonitorAt.
	// BACKUP_SCHEDULE_MONITOR sets it, and it is off unless set.
	ScheduleMonitor bool
	// MonitorAt is the time of day of the scheduled backup:monitor.
	// BACKUP_MONITOR_AT sets it, and it is 03:00 unless set.
	MonitorAt string
}

// Backup is the package. Install it with laravel.Options.Packages.
type Backup struct {
	configure []func(cfg *Config)
	cfg       Config
	key       []byte
	basePath  string
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment:
//
//	backup.New(func(cfg *backup.Config) {
//		cfg.Exclude = append(cfg.Exclude, "storage/app/cache")
//	})
func New(configure ...func(cfg *Config)) *Backup {
	return &Backup{configure: configure}
}

// Register installs the package in an application.
func (b *Backup) Register(app *laravel.Registrar) error {
	env := app.Env()
	appCfg := app.Config()

	databases := env.List("BACKUP_DATABASES")
	if _, set := env.Lookup("BACKUP_DATABASES"); !set && (appCfg.Database.URL != "" || appCfg.Database.Default != "") {
		databases = []string{DefaultConnection}
	}
	disks := env.List("BACKUP_DISKS")
	if len(disks) == 0 {
		disks = []string{"local"}
	}

	cfg := Config{
		Name:          env.String("BACKUP_NAME", appCfg.App.Name),
		Disks:         disks,
		Databases:     databases,
		Paths:         env.List("BACKUP_PATHS"),
		Exclude:       env.List("BACKUP_EXCLUDE"),
		TempDir:       env.String("BACKUP_TEMP_DIR", ""),
		DumpTimeout:   time.Duration(env.Int("BACKUP_DUMP_TIMEOUT", 3600)) * time.Second,
		EncryptionKey: env.String("BACKUP_ENCRYPTION_KEY", ""),
		Retention: Retention{
			KeepAllDays:       env.Int("BACKUP_KEEP_ALL_DAYS", 7),
			KeepDailyDays:     env.Int("BACKUP_KEEP_DAILY_DAYS", 16),
			KeepWeeklyWeeks:   env.Int("BACKUP_KEEP_WEEKLY_WEEKS", 8),
			KeepMonthlyMonths: env.Int("BACKUP_KEEP_MONTHLY_MONTHS", 4),
			MaxStorageMB:      env.Int("BACKUP_MAX_STORAGE_MB", 5000),
		},
		MaxAge:             time.Duration(env.Int("BACKUP_MONITOR_MAX_AGE_DAYS", 1)) * 24 * time.Hour,
		MaxStorageMB:       env.Int("BACKUP_MONITOR_MAX_STORAGE_MB", 5000),
		NotifyMail:         env.List("BACKUP_NOTIFY_MAIL"),
		NotifySlackWebhook: env.String("BACKUP_NOTIFY_SLACK_WEBHOOK", ""),
		NotifySuccess:      env.Bool("BACKUP_NOTIFY_SUCCESS", false),
		ScheduleRun:        env.Bool("BACKUP_SCHEDULE_RUN", false),
		RunAt:              env.String("BACKUP_RUN_AT", "01:30"),
		ScheduleClean:      env.Bool("BACKUP_SCHEDULE_CLEAN", false),
		CleanAt:            env.String("BACKUP_CLEAN_AT", "01:00"),
		ScheduleMonitor:    env.Bool("BACKUP_SCHEDULE_MONITOR", false),
		MonitorAt:          env.String("BACKUP_MONITOR_AT", "03:00"),
	}
	for _, change := range b.configure {
		change(&cfg)
	}
	if cfg.Strategy == nil {
		cfg.Strategy = cfg.Retention
	}

	key, err := cfg.check(app)
	if err != nil {
		return err
	}
	b.cfg, b.key, b.basePath = cfg, key, appCfg.App.BasePath

	app.Services(b)
	app.Commands(
		&RunCommand{backup: b},
		&ListCommand{backup: b},
		&CleanCommand{backup: b},
		&MonitorCommand{backup: b},
		&DecryptCommand{backup: b},
	)
	if cfg.ScheduleRun || cfg.ScheduleClean || cfg.ScheduleMonitor {
		app.Schedule(func(ctx context.Context, s *schedule.Schedule) {
			if cfg.ScheduleClean {
				s.Command("backup:clean").DailyAt(cfg.CleanAt).WithoutOverlapping()
			}
			if cfg.ScheduleRun {
				s.Command("backup:run").DailyAt(cfg.RunAt).WithoutOverlapping()
			}
			if cfg.ScheduleMonitor {
				s.Command("backup:monitor").DailyAt(cfg.MonitorAt)
			}
		})
	}

	return nil
}

// timeOfDay matches the times of day the scheduler accepts, such as 01:30.
var timeOfDay = regexp.MustCompile(`^([01]?[0-9]|2[0-3]):[0-5][0-9]$`)

// check returns a descriptive error for each setting that can't work, and
// the decoded encryption key.
func (cfg Config) check(app *laravel.Registrar) ([]byte, error) {
	appCfg := app.Config()
	var errs []error
	if cfg.Name == "" || cfg.Name == "." || cfg.Name == ".." || strings.ContainsAny(cfg.Name, `/\`) {
		errs = append(errs, fmt.Errorf("backup: the backup name %q can't be a directory name: set BACKUP_NAME to a name without slashes", cfg.Name))
	}
	if len(cfg.Disks) == 0 {
		errs = append(errs, errors.New("backup: there are no disks to store backups on: set BACKUP_DISKS"))
	}
	for _, disk := range cfg.Disks {
		if _, ok := appCfg.Filesystems.Disks[disk]; !ok {
			errs = append(errs, fmt.Errorf("backup: BACKUP_DISKS names the disk %q, which isn't in config.Filesystems.Disks", disk))
		}
	}
	for _, name := range cfg.Databases {
		if name == DefaultConnection {
			if appCfg.Database.URL == "" && appCfg.Database.Default == "" {
				errs = append(errs, errors.New("backup: BACKUP_DATABASES names the default database, but DATABASE_URL isn't set"))
			}
			continue
		}
		if _, ok := appCfg.Database.Connections[name]; !ok {
			errs = append(errs, fmt.Errorf("backup: BACKUP_DATABASES names the connection %q, which isn't in config.Database.Connections", name))
		}
	}
	if len(cfg.Databases) == 0 && len(cfg.Paths) == 0 {
		errs = append(errs, errors.New("backup: there is nothing to back up: set BACKUP_DATABASES or BACKUP_PATHS"))
	}
	for _, pattern := range slices.Concat(cfg.Paths, cfg.Exclude) {
		if err := checkGlob(pattern); err != nil {
			errs = append(errs, fmt.Errorf("backup: the path %q isn't a valid glob: %w", pattern, err))
		}
	}
	if cfg.DumpTimeout < 0 {
		errs = append(errs, fmt.Errorf("backup: the dump timeout can't be negative, but it is %s", cfg.DumpTimeout))
	}
	var key []byte
	if cfg.EncryptionKey != "" {
		var err error
		if key, err = ParseKey(cfg.EncryptionKey); err != nil {
			errs = append(errs, fmt.Errorf("backup: BACKUP_ENCRYPTION_KEY %w", err))
		}
	}
	if err := cfg.Retention.check(); err != nil {
		errs = append(errs, err)
	}
	if cfg.MaxAge <= 0 {
		errs = append(errs, errors.New("backup: the newest backup must be allowed to be at least a day old: set BACKUP_MONITOR_MAX_AGE_DAYS to 1 or more"))
	}
	if cfg.MaxStorageMB < 0 {
		errs = append(errs, errors.New("backup: BACKUP_MONITOR_MAX_STORAGE_MB can't be negative: set it to 0 to turn the check off"))
	}
	for variable, at := range map[string]string{"BACKUP_RUN_AT": cfg.RunAt, "BACKUP_CLEAN_AT": cfg.CleanAt, "BACKUP_MONITOR_AT": cfg.MonitorAt} {
		if !timeOfDay.MatchString(at) {
			errs = append(errs, fmt.Errorf("backup: %s is %q, which isn't a time of day such as 01:30", variable, at))
		}
	}

	return key, errors.Join(errs...)
}

// Config returns the settings the package registered with.
func (b *Backup) Config() Config {
	return b.cfg
}

// From returns the Backup that ctx's application installed. It panics if the
// application didn't list the package in laravel.Options.Packages.
func From(ctx context.Context) *Backup {
	return laravel.ServicesOf[*Backup](ctx)
}
