package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// DBSpec describes database connection parameters for hot logical dump/restore inside a container.
type DBSpec struct {
	Type      string // db_mysql | db_postgres | db_redis | db_mongo | db_sqlite
	Container string
	DBName    string
	User      string
	Password  string
	Host      string
	Port      int
	Path      string // sqlite database path inside container
	ExtraArgs string
}

// CheckDBTools verifies the required dump binary exists inside the target container.
func (c *Client) CheckDBTools(ctx context.Context, spec DBSpec) (string, error) {
	var checkCmd string
	switch spec.Type {
	case "db_mysql":
		checkCmd = "command -v mariadb-dump >/dev/null 2>&1 && echo mariadb-dump || (command -v mysqldump >/dev/null 2>&1 && echo mysqldump)"
	case "db_postgres":
		checkCmd = "command -v pg_dump >/dev/null 2>&1 && echo pg_dump"
	case "db_redis":
		checkCmd = "command -v redis-cli >/dev/null 2>&1 && echo redis-cli || (command -v valkey-cli >/dev/null 2>&1 && echo valkey-cli)"
	case "db_mongo":
		checkCmd = "command -v mongodump >/dev/null 2>&1 && echo mongodump"
	case "db_sqlite":
		checkCmd = "command -v sqlite3 >/dev/null 2>&1 && echo sqlite3"
	default:
		return "", fmt.Errorf("unsupported db type: %s", spec.Type)
	}
	var out bytes.Buffer
	_, err := c.ExecStream(ctx, spec.Container, []string{"sh", "-c", checkCmd}, nil, nil, &out)
	if err != nil {
		return "", err
	}
	tool := strings.TrimSpace(out.String())
	if tool == "" {
		return "", fmt.Errorf("required dump tool not found in container %s", spec.Container)
	}
	return tool, nil
}

// DumpDatabase streams a consistent logical database backup from inside the container to destFile.
func (c *Client) DumpDatabase(ctx context.Context, spec DBSpec, destFile string) (int64, error) {
	cmd, env, err := buildDumpCommand(spec)
	if err != nil {
		return 0, err
	}

	out, err := os.Create(destFile)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	_, execErr := c.ExecStream(ctx, spec.Container, []string{"sh", "-c", cmd}, env, nil, out)
	if execErr != nil {
		return 0, execErr
	}
	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() == 0 {
		return 0, fmt.Errorf("database dump produced empty output for %s", spec.Container)
	}
	return info.Size(), nil
}

// RestoreDatabase streams a dump file into a running database container via stdin.
func (c *Client) RestoreDatabase(ctx context.Context, spec DBSpec, dumpFile string) error {
	f, err := os.Open(dumpFile)
	if err != nil {
		return err
	}
	defer f.Close()

	cmd, env, err := buildRestoreCommand(spec)
	if err != nil {
		return err
	}

	_, err = c.ExecStream(ctx, spec.Container, []string{"sh", "-c", cmd}, env, f, io.Discard)
	return err
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func buildDumpCommand(spec DBSpec) (string, []string, error) {
	var env []string
	switch spec.Type {
	case "db_mysql":
		if spec.Password != "" {
			env = append(env, "MYSQL_PWD="+spec.Password)
		}
		user := spec.User
		if user == "" {
			user = "root"
		}
		args := []string{
			"DUMP_BIN=$(command -v mariadb-dump || command -v mysqldump);",
			"\"$DUMP_BIN\"",
			"-u" + shellQuote(user),
			"--single-transaction", "--routines", "--triggers", "--quick",
		}
		if spec.Host != "" {
			args = append(args, "-h", shellQuote(spec.Host))
		}
		if spec.Port > 0 {
			args = append(args, fmt.Sprintf("-P%d", spec.Port))
		}
		if spec.ExtraArgs != "" {
			args = append(args, spec.ExtraArgs)
		}
		if spec.DBName == "" || spec.DBName == "*" {
			args = append(args, "--all-databases")
		} else {
			args = append(args, "--databases", shellQuote(spec.DBName))
		}
		return strings.Join(args, " "), env, nil

	case "db_postgres":
		if spec.Password != "" {
			env = append(env, "PGPASSWORD="+spec.Password)
		}
		user := spec.User
		if user == "" {
			user = "postgres"
		}
		hostArg := ""
		if spec.Host != "" {
			hostArg += " -h " + shellQuote(spec.Host)
		}
		if spec.Port > 0 {
			hostArg += fmt.Sprintf(" -p %d", spec.Port)
		}
		extra := ""
		if spec.ExtraArgs != "" {
			extra = " " + spec.ExtraArgs
		}
		if spec.DBName == "" || spec.DBName == "*" {
			return fmt.Sprintf("pg_dumpall -U %s --clean --if-exists%s%s", shellQuote(user), hostArg, extra), env, nil
		}
		return fmt.Sprintf("pg_dump -U %s --clean --if-exists%s%s %s", shellQuote(user), hostArg, extra, shellQuote(spec.DBName)), env, nil

	case "db_redis":
		if spec.Password != "" {
			env = append(env, "REDISCLI_AUTH="+spec.Password)
		}
		hostArg := ""
		if spec.Host != "" {
			hostArg += " -h " + shellQuote(spec.Host)
		}
		if spec.Port > 0 {
			hostArg += fmt.Sprintf(" -p %d", spec.Port)
		}
		return fmt.Sprintf("CLI=$(command -v redis-cli || command -v valkey-cli); $CLI%s --rdb /tmp/dv_redis_dump.rdb >/dev/null && cat /tmp/dv_redis_dump.rdb && rm -f /tmp/dv_redis_dump.rdb", hostArg), env, nil

	case "db_mongo":
		args := []string{"mongodump", "--archive"}
		if spec.Host != "" {
			args = append(args, "--host", shellQuote(spec.Host))
		}
		if spec.Port > 0 {
			args = append(args, fmt.Sprintf("--port=%d", spec.Port))
		}
		if spec.User != "" {
			args = append(args, "--username", shellQuote(spec.User), "--authenticationDatabase=admin")
		}
		if spec.Password != "" {
			args = append(args, "--password", shellQuote(spec.Password))
		}
		if spec.DBName != "" && spec.DBName != "*" {
			args = append(args, "--db", shellQuote(spec.DBName))
		}
		if spec.ExtraArgs != "" {
			args = append(args, spec.ExtraArgs)
		}
		return strings.Join(args, " "), env, nil

	case "db_sqlite":
		if spec.Path == "" {
			return "", nil, fmt.Errorf("sqlite path is required")
		}
		return fmt.Sprintf("sqlite3 %s \".backup '/tmp/dv_sqlite_dump.db'\" && cat /tmp/dv_sqlite_dump.db && rm -f /tmp/dv_sqlite_dump.db", shellQuote(spec.Path)), env, nil

	default:
		return "", nil, fmt.Errorf("unsupported db type: %s", spec.Type)
	}
}

func buildRestoreCommand(spec DBSpec) (string, []string, error) {
	var env []string
	switch spec.Type {
	case "db_mysql":
		if spec.Password != "" {
			env = append(env, "MYSQL_PWD="+spec.Password)
		}
		user := spec.User
		if user == "" {
			user = "root"
		}
		args := []string{"BIN=$(command -v mariadb || command -v mysql);", "\"$BIN\"", "-u" + shellQuote(user)}
		if spec.Host != "" {
			args = append(args, "-h", shellQuote(spec.Host))
		}
		if spec.Port > 0 {
			args = append(args, fmt.Sprintf("-P%d", spec.Port))
		}
		if spec.DBName != "" && spec.DBName != "*" {
			args = append(args, shellQuote(spec.DBName))
		}
		return strings.Join(args, " "), env, nil

	case "db_postgres":
		if spec.Password != "" {
			env = append(env, "PGPASSWORD="+spec.Password)
		}
		user := spec.User
		if user == "" {
			user = "postgres"
		}
		args := []string{"psql", "-v", "ON_ERROR_STOP=1", "-U", shellQuote(user)}
		if spec.Host != "" {
			args = append(args, "-h", shellQuote(spec.Host))
		}
		if spec.Port > 0 {
			args = append(args, fmt.Sprintf("-p %d", spec.Port))
		}
		if spec.DBName != "" && spec.DBName != "*" {
			args = append(args, "-d", shellQuote(spec.DBName))
		} else {
			args = append(args, "-d", "postgres")
		}
		return strings.Join(args, " "), env, nil

	case "db_mongo":
		args := []string{"mongorestore", "--archive", "--drop"}
		if spec.Host != "" {
			args = append(args, "--host", shellQuote(spec.Host))
		}
		if spec.Port > 0 {
			args = append(args, fmt.Sprintf("--port=%d", spec.Port))
		}
		if spec.User != "" {
			args = append(args, "--username", shellQuote(spec.User), "--authenticationDatabase=admin")
		}
		if spec.Password != "" {
			args = append(args, "--password", shellQuote(spec.Password))
		}
		return strings.Join(args, " "), env, nil

	default:
		return "", nil, fmt.Errorf("direct stream restore not supported for %s (use volume mount restore)", spec.Type)
	}
}
