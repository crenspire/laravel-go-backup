package backup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/process"
)

// A dump is a database dump written to a temporary file.
type dump struct {
	// entry is the dump's name in the archive, such as db-dumps/default.sql.
	entry string
	// path is the temporary file.
	path string
}

// connectionSettings returns the settings of the database connection that
// name names: "default" for the application's default database, or a
// named connection.
func connectionSettings(cfg *config.Config, name string) (config.Connection, error) {
	if name == DefaultConnection && cfg.Database.Default == "" {
		return cfg.Database.Connection, nil
	}
	if name == DefaultConnection {
		name = cfg.Database.Default
	}
	conn, ok := cfg.Database.Connections[name]
	if !ok {
		return config.Connection{}, fmt.Errorf("backup: there's no database connection named %q in config.Database.Connections", name)
	}

	return conn, nil
}

// dumpDatabase dumps the database that the connection name names into a
// file in dir.
func (b *Backup) dumpDatabase(ctx context.Context, name, dir string) (dump, error) {
	settings, err := connectionSettings(config.From(ctx), name)
	if err != nil {
		return dump{}, err
	}
	raw := cmp.Or(settings.WriteURL, settings.URL)
	if raw == "" {
		return dump{}, fmt.Errorf("backup: the database connection %q has no URL", name)
	}
	scheme, _, _ := strings.Cut(raw, ":")
	file := safeFileName(name)

	switch strings.ToLower(scheme) {
	case "sqlite":
		target := filepath.Join(dir, file+".sqlite")
		if err := b.dumpSQLite(ctx, name, target); err != nil {
			return dump{}, err
		}

		return dump{entry: "db-dumps/" + file + ".sqlite", path: target}, nil
	case "postgres", "postgresql":
		target := filepath.Join(dir, file+".sql")
		args, env, err := postgresArguments(ctx, raw, nil)
		if err != nil {
			return dump{}, fmt.Errorf("backup: the database connection %q: %w", name, err)
		}
		if err := b.runDump(ctx, target, env, "pg_dump", args...); err != nil {
			return dump{}, err
		}

		return dump{entry: "db-dumps/" + file + ".sql", path: target}, nil
	case "mysql", "mariadb":
		target := filepath.Join(dir, file+".sql")
		args, env, err := mysqlArguments(ctx, raw, nil)
		if err != nil {
			return dump{}, fmt.Errorf("backup: the database connection %q: %w", name, err)
		}
		if err := b.runDump(ctx, target, env, "mysqldump", args...); err != nil {
			return dump{}, err
		}

		return dump{entry: "db-dumps/" + file + ".sql", path: target}, nil
	}

	return dump{}, fmt.Errorf("backup: the database connection %q uses %s, which backup can't dump: it dumps PostgreSQL, MySQL, MariaDB, and SQLite", name, scheme)
}

// runDump runs a dump program with the environment env (which holds the
// password, so it never appears in the program's arguments) and writes its
// output to target.
func (b *Backup) runDump(ctx context.Context, target string, env [][2]string, program string, args ...string) error {
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	runner := process.Stdout(out).Quietly().Timeout(b.cfg.DumpTimeout).EnsureSuccessful()
	for _, variable := range env {
		runner = runner.Env(variable[0], variable[1])
	}
	_, err = runner.Run(ctx, program, args...)
	if err := errors.Join(err, out.Close()); err != nil {
		return fmt.Errorf("backup: %s failed: %w", program, err)
	}

	return nil
}

// dumpSQLite copies a SQLite database to target with VACUUM INTO, which
// writes a consistent snapshot, including what is still in the write-ahead
// log, while other connections keep writing.
func (b *Backup) dumpSQLite(ctx context.Context, name, target string) error {
	conn := ctx
	if name != DefaultConnection {
		conn = db.Connection(ctx, name)
	}
	if db.InTransaction(conn) {
		return fmt.Errorf("backup: the SQLite database %q can't be copied inside a transaction: run the backup outside one", name)
	}
	if _, err := db.Exec(conn, "vacuum into ?", target); err != nil {
		return fmt.Errorf("backup: copying the SQLite database %q: %w", name, err)
	}

	return nil
}

// credentials returns the user and password in a database URL, from its
// user info or its user and password query parameters.
func credentials(u *url.URL) (user, password string) {
	query := u.Query()
	user, password = query.Get("user"), query.Get("password")
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			password = p
		}
	}

	return user, password
}

// resolvePassword asks the connection's Password callback for the password,
// when it has one.
func resolvePassword(ctx context.Context, callback func(context.Context, passwordRequest) (string, error), host string, port int, user, password string) (string, error) {
	if callback == nil {
		return password, nil
	}

	return callback(ctx, passwordRequest{Host: host, Port: port, Username: user})
}

// postgresArguments returns pg_dump's arguments for the URL, and its
// environment, which holds the password in PGPASSWORD.
func postgresArguments(ctx context.Context, raw string, callback func(context.Context, passwordRequest) (string, error)) (args []string, env [][2]string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, nil, errors.New("the database URL isn't valid")
	}
	query := u.Query()
	user, password := credentials(u)
	host := cmp.Or(u.Hostname(), query.Get("host"))
	port := cmp.Or(u.Port(), query.Get("port"))
	password, err = resolvePassword(ctx, callback, cmp.Or(host, "localhost"), parsePort(port, 5432), user, password)
	if err != nil {
		return nil, nil, err
	}

	for flag, value := range map[string]string{
		"--host":     host,
		"--port":     port,
		"--username": user,
		"--dbname":   cmp.Or(strings.TrimPrefix(u.Path, "/"), query.Get("dbname")),
	} {
		if value != "" {
			args = append(args, flag+"="+value)
		}
	}
	slices.Sort(args)
	args = append(args, "--no-password")
	if password != "" {
		env = append(env, [2]string{"PGPASSWORD", password})
	}
	if mode := query.Get("sslmode"); mode != "" {
		env = append(env, [2]string{"PGSSLMODE", mode})
	}

	return args, env, nil
}

// mysqlArguments returns mysqldump's arguments for the URL, and its
// environment, which holds the password in MYSQL_PWD.
func mysqlArguments(ctx context.Context, raw string, callback func(context.Context, passwordRequest) (string, error)) (args []string, env [][2]string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, nil, errors.New("the database URL isn't valid")
	}
	user, password := credentials(u)
	host := cmp.Or(u.Hostname(), "127.0.0.1")
	port := cmp.Or(u.Port(), "3306")
	password, err = resolvePassword(ctx, callback, host, parsePort(port, 3306), user, password)
	if err != nil {
		return nil, nil, err
	}
	database := strings.TrimPrefix(u.Path, "/")
	if database == "" {
		return nil, nil, errors.New("the database URL names no database")
	}

	// Go's MySQL driver connects over TCP, so mysqldump does too, even to
	// localhost.
	args = []string{
		"--protocol=tcp",
		"--host=" + host,
		"--port=" + port,
		"--single-transaction",
		"--routines",
		"--triggers",
		"--no-tablespaces",
	}
	if user != "" {
		args = append(args, "--user="+user)
	}
	args = append(args, database)
	if password != "" {
		env = append(env, [2]string{"MYSQL_PWD", password})
	}

	return args, env, nil
}

func parsePort(raw string, fallback int) int {
	if port, err := strconv.Atoi(raw); err == nil && port > 0 {
		return port
	}

	return fallback
}

// safeFileName returns name with every character but letters, digits, -, _,
// and . replaced, for a file name.
func safeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}

		return '_'
	}, name)
}

// passwordRequest describes the server a password is for. Laravel Go v0.3
// connections have no password callback, so the dumps only use the password
// in the connection URL; this keeps the hook ready for when they do.
type passwordRequest struct {
	Host     string
	Port     int
	Username string
}
