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

// ResolveDBSpec inspects a local DB container's environment and command (when Host is empty)
// to auto-fill missing credentials or override placeholder UI defaults ("postgres"/"root")
// when the container was initialized with another user (e.g. POSTGRES_USER=root).
// Returns the resolved spec and a non-secret human-readable note when auto-resolved.
func (c *Client) ResolveDBSpec(ctx context.Context, spec DBSpec) (DBSpec, string) {
	if spec.Host != "" || spec.Container == "" {
		return spec, ""
	}
	ins, err := c.InspectContainer(ctx, spec.Container)
	if err != nil || ins == nil {
		return spec, ""
	}
	envMap := parseEnvSlice(ins.Config.Env)
	resolved, note, probe := resolveDBSpecFromInspect(spec, envMap, ins.Config.Cmd)
	switch probe {
	case "postgres_env_user":
		if !c.canConnectPostgres(ctx, resolved) {
			altUser := firstNonEmpty(envMap["POSTGRES_USER"], envMap["PGUSER"])
			altPass := firstNonEmpty(envMap["POSTGRES_PASSWORD"], envMap["PGPASSWORD"])
			resolved.User = altUser
			if resolved.Password == "" && altPass != "" {
				resolved.Password = altPass
			}
			note = fmt.Sprintf("检测到默认用户 postgres 不存在，自动切换为容器环境变量 POSTGRES_USER=%s", altUser)
		}
	case "mysql_fallback_user":
		if !c.canConnectMySQL(ctx, resolved) {
			appUser := firstNonEmpty(envMap["MYSQL_USER"], envMap["MARIADB_USER"])
			appPass := firstNonEmpty(envMap["MYSQL_PASSWORD"], envMap["MARIADB_PASSWORD"])
			resolved.User = appUser
			resolved.Password = appPass
			note = fmt.Sprintf("MySQL root 无密码连接不可用，自动切换为容器用户 %s", appUser)
		}
	}
	return resolved, note
}

func (c *Client) canConnectPostgres(ctx context.Context, spec DBSpec) bool {
	var env []string
	if spec.Password != "" {
		env = append(env, "PGPASSWORD="+spec.Password)
	}
	cmd := fmt.Sprintf("psql -U %s -d template1 -c 'SELECT 1' >/dev/null 2>&1", shellQuote(spec.User))
	_, err := c.ExecStream(ctx, spec.Container, []string{"sh", "-c", cmd}, env, nil, io.Discard)
	return err == nil
}

func (c *Client) canConnectMySQL(ctx context.Context, spec DBSpec) bool {
	var env []string
	if spec.Password != "" {
		env = append(env, "MYSQL_PWD="+spec.Password)
	}
	cmd := fmt.Sprintf("CLI=$(command -v mariadb || command -v mysql); [ -n \"$CLI\" ] && \"$CLI\" -u%s -e 'SELECT 1' >/dev/null 2>&1", shellQuote(spec.User))
	_, err := c.ExecStream(ctx, spec.Container, []string{"sh", "-c", cmd}, env, nil, io.Discard)
	return err == nil
}

func resolveDBSpecFromInspect(spec DBSpec, env map[string]string, cmd []string) (DBSpec, string, string) {
	origUser := spec.User
	hadPass := spec.Password != ""
	var notes []string
	probe := ""

	switch spec.Type {
	case "db_postgres":
		envUser := firstNonEmpty(env["POSTGRES_USER"], env["PGUSER"])
		envPass := firstNonEmpty(env["POSTGRES_PASSWORD"], env["PGPASSWORD"])
		if spec.User == "" {
			spec.User = firstNonEmpty(envUser, "postgres")
			if envUser != "" {
				notes = append(notes, "用户="+spec.User+" (来自容器环境变量)")
			}
			if spec.Password == "" && envPass != "" {
				spec.Password = envPass
				notes = append(notes, "密码来自容器环境变量")
			}
		} else if spec.User == "postgres" && envUser != "" && envUser != "postgres" {
			probe = "postgres_env_user"
		} else if spec.Password == "" && envPass != "" && (spec.User == envUser || (envUser == "" && spec.User == "postgres")) {
			spec.Password = envPass
			notes = append(notes, "密码来自容器环境变量")
		}

	case "db_mysql":
		rootPass := firstNonEmpty(env["MYSQL_ROOT_PASSWORD"], env["MARIADB_ROOT_PASSWORD"])
		appUser := firstNonEmpty(env["MYSQL_USER"], env["MARIADB_USER"])
		appPass := firstNonEmpty(env["MYSQL_PASSWORD"], env["MARIADB_PASSWORD"])
		allowEmpty := env["MYSQL_ALLOW_EMPTY_PASSWORD"] != "" || env["MARIADB_ALLOW_EMPTY_PASSWORD"] != ""
		randomRoot := env["MYSQL_RANDOM_ROOT_PASSWORD"] != "" || env["MARIADB_RANDOM_ROOT_PASSWORD"] != ""

		if spec.User == "" {
			if rootPass != "" || allowEmpty || !randomRoot || appUser == "" {
				spec.User = "root"
				if spec.Password == "" && rootPass != "" {
					spec.Password = rootPass
					notes = append(notes, "root 密码来自容器环境变量")
				}
			} else {
				spec.User = appUser
				if spec.Password == "" && appPass != "" {
					spec.Password = appPass
				}
				notes = append(notes, "用户="+spec.User+" (来自容器环境变量)")
			}
		} else if spec.User == "root" && spec.Password == "" {
			if rootPass != "" {
				spec.Password = rootPass
				notes = append(notes, "root 密码来自容器环境变量")
			} else if appUser != "" && appPass != "" && !allowEmpty {
				probe = "mysql_fallback_user"
			}
		} else if spec.Password == "" && appUser != "" && spec.User == appUser && appPass != "" {
			spec.Password = appPass
			notes = append(notes, "密码来自容器环境变量")
		}

	case "db_redis":
		redisPass := firstNonEmpty(env["REDIS_PASSWORD"], env["REDISCLI_AUTH"], env["VALKEY_PASSWORD"], extractRedisRequirePass(cmd))
		if spec.Password == "" && redisPass != "" {
			spec.Password = redisPass
			notes = append(notes, "Redis 密码来自容器配置")
		}

	case "db_mongo":
		rootUser := env["MONGO_INITDB_ROOT_USERNAME"]
		rootPass := env["MONGO_INITDB_ROOT_PASSWORD"]
		if spec.User == "" || (spec.User == "root" && spec.Password == "") {
			if rootUser != "" {
				spec.User = rootUser
				if spec.Password == "" && rootPass != "" {
					spec.Password = rootPass
				}
				notes = append(notes, "Mongo 凭据来自容器环境变量")
			} else if spec.User == "root" && spec.Password == "" {
				spec.User = ""
				notes = append(notes, "Mongo 未启用 root 认证环境变量，改用无认证连接")
			}
		}
	}

	if origUser == "" && hadPass && spec.User != "" && len(notes) == 0 {
		notes = append(notes, "用户="+spec.User)
	}
	return spec, strings.Join(notes, "; "), probe
}

func parseEnvSlice(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			m[k] = v
		}
	}
	return m
}

func extractRedisRequirePass(cmd []string) string {
	for i, arg := range cmd {
		if arg == "--requirepass" && i+1 < len(cmd) {
			return cmd[i+1]
		}
		if v, ok := strings.CutPrefix(arg, "--requirepass="); ok {
			return v
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// DumpDatabase streams a consistent logical database backup from inside the container to destFile.
func (c *Client) DumpDatabase(ctx context.Context, spec DBSpec, destFile string) (int64, error) {
	spec, _ = c.ResolveDBSpec(ctx, spec)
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
	spec, _ = c.ResolveDBSpec(ctx, spec)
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
