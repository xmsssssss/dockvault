package docker

import (
	"context"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DiscoveredContainer presents an annotated container view for the UI.
type DiscoveredContainer struct {
	ID             string       `json:"id"`
	ShortID        string       `json:"short_id"`
	Name           string       `json:"name"`
	Image          string       `json:"image"`
	State          string       `json:"state"`
	Status         string       `json:"status"`
	ComposeProject string       `json:"compose_project"`
	ComposeService string       `json:"compose_service"`
	DetectedDBType string       `json:"detected_db_type"` // "" | db_mysql | db_postgres | db_redis | db_mongo
	DetectedDBUser string       `json:"detected_db_user,omitempty"`
	DetectedDBName string       `json:"detected_db_name,omitempty"`
	Mounts         []MountPoint `json:"mounts"`
}

// ContainerSnapshot captures non-secret runtime metadata for disaster recovery reference.
type ContainerSnapshot struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Ports         []string          `json:"ports"`
	MaskedEnv     []string          `json:"masked_env"`
	Networks      []string          `json:"networks"`
	RestartPolicy string            `json:"restart_policy"`
	Mounts        []MountPoint      `json:"mounts"`
	Labels        map[string]string `json:"labels,omitempty"`
}

// DiscoverResources lists all containers (grouped with Compose & DB hints) and Docker volumes.
func (c *Client) DiscoverResources(ctx context.Context) ([]DiscoveredContainer, []VolumeSummary, error) {
	containers, err := c.ListContainers(ctx, true)
	if err != nil {
		return nil, nil, err
	}
	volumes, err := c.ListVolumes(ctx)
	if err != nil {
		volumes = nil
	}

	out := make([]DiscoveredContainer, 0, len(containers))
	for _, ctr := range containers {
		name := ""
		if len(ctr.Names) > 0 {
			name = strings.TrimPrefix(ctr.Names[0], "/")
		}
		shortID := ctr.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		dbType := DetectDBType(ctr.Image)
		var dbUser, dbName string
		if dbType != "" {
			if ins, iErr := c.InspectContainer(ctx, ctr.ID); iErr == nil && ins != nil {
				env := parseEnvSlice(ins.Config.Env)
				switch dbType {
				case "db_postgres":
					dbUser = firstNonEmpty(env["POSTGRES_USER"], env["PGUSER"], "postgres")
					dbName = firstNonEmpty(env["POSTGRES_DB"], env["PGDATABASE"])
				case "db_mysql":
					if env["MYSQL_ROOT_PASSWORD"] != "" || env["MARIADB_ROOT_PASSWORD"] != "" || env["MYSQL_ALLOW_EMPTY_PASSWORD"] != "" || env["MARIADB_ALLOW_EMPTY_PASSWORD"] != "" {
						dbUser = "root"
					} else {
						dbUser = firstNonEmpty(env["MYSQL_USER"], env["MARIADB_USER"], "root")
					}
					dbName = firstNonEmpty(env["MYSQL_DATABASE"], env["MARIADB_DATABASE"])
				case "db_mongo":
					dbUser = env["MONGO_INITDB_ROOT_USERNAME"]
					dbName = env["MONGO_INITDB_DATABASE"]
				}
			}
		}
		out = append(out, DiscoveredContainer{
			ID:             ctr.ID,
			ShortID:        shortID,
			Name:           name,
			Image:          ctr.Image,
			State:          ctr.State,
			Status:         ctr.Status,
			ComposeProject: ctr.Labels["com.docker.compose.project"],
			ComposeService: ctr.Labels["com.docker.compose.service"],
			DetectedDBType: dbType,
			DetectedDBUser: dbUser,
			DetectedDBName: dbName,
			Mounts:         ctr.Mounts,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ComposeProject != out[j].ComposeProject {
			return out[i].ComposeProject < out[j].ComposeProject
		}
		return out[i].Name < out[j].Name
	})
	return out, volumes, nil
}

// DetectDBType infers the database engine type from a Docker image reference.
func DetectDBType(image string) string {
	lower := strings.ToLower(image)
	switch {
	case strings.Contains(lower, "mysql") || strings.Contains(lower, "mariadb") || strings.Contains(lower, "percona"):
		return "db_mysql"
	case strings.Contains(lower, "postgres") || strings.Contains(lower, "timescale") || strings.Contains(lower, "postgis"):
		return "db_postgres"
	case strings.Contains(lower, "redis") || strings.Contains(lower, "valkey"):
		return "db_redis"
	case strings.Contains(lower, "mongo"):
		return "db_mongo"
	default:
		return ""
	}
}

// CaptureSnapshot inspects a container and returns a sanitized snapshot with secret env vars masked.
func (c *Client) CaptureSnapshot(ctx context.Context, idOrName string) (*ContainerSnapshot, error) {
	ins, err := c.InspectContainer(ctx, idOrName)
	if err != nil {
		return nil, err
	}
	ports := make([]string, 0)
	for cPort, bindings := range ins.HostConfig.PortBindings {
		for _, b := range bindings {
			hostPart := b.HostPort
			if b.HostIP != "" && b.HostIP != "0.0.0.0" {
				hostPart = b.HostIP + ":" + b.HostPort
			}
			ports = append(ports, hostPart+":"+cPort)
		}
	}
	sort.Strings(ports)

	networks := make([]string, 0, len(ins.NetworkSettings.Networks))
	for netName := range ins.NetworkSettings.Networks {
		networks = append(networks, netName)
	}
	sort.Strings(networks)

	return &ContainerSnapshot{
		Name:          strings.TrimPrefix(ins.Name, "/"),
		Image:         ins.Config.Image,
		Ports:         ports,
		MaskedEnv:     MaskSensitiveEnv(ins.Config.Env),
		Networks:      networks,
		RestartPolicy: ins.HostConfig.RestartPolicy.Name,
		Mounts:        ins.Mounts,
	}, nil
}

// MaskSensitiveEnv redacts environment variable values whose keys look like credentials.
func MaskSensitiveEnv(envList []string) []string {
	masked := make([]string, 0, len(envList))
	sensitiveTokens := []string{"PASS", "PWD", "SECRET", "TOKEN", "KEY", "DSN", "AUTH", "CREDENTIAL"}
	for _, entry := range envList {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 {
			masked = append(masked, entry)
			continue
		}
		upperKey := strings.ToUpper(parts[0])
		isSensitive := false
		for _, tok := range sensitiveTokens {
			if strings.Contains(upperKey, tok) {
				isSensitive = true
				break
			}
		}
		if isSensitive && parts[1] != "" {
			masked = append(masked, parts[0]+"=***REDACTED***")
		} else {
			masked = append(masked, entry)
		}
	}
	return masked
}

// GenerateComposeYAML synthesizes a reference docker-compose.yml from container snapshots.
func GenerateComposeYAML(snapshots []ContainerSnapshot) string {
	if len(snapshots) == 0 {
		return ""
	}
	services := make(map[string]any, len(snapshots))
	for _, s := range snapshots {
		svc := map[string]any{
			"image":          s.Image,
			"container_name": s.Name,
		}
		if s.RestartPolicy != "" {
			svc["restart"] = s.RestartPolicy
		}
		if len(s.Ports) > 0 {
			svc["ports"] = s.Ports
		}
		if len(s.MaskedEnv) > 0 {
			svc["environment"] = s.MaskedEnv
		}
		vols := make([]string, 0, len(s.Mounts))
		for _, m := range s.Mounts {
			src := m.Source
			if m.Type == "volume" && m.Name != "" {
				src = m.Name
			}
			line := src + ":" + m.Destination
			if !m.RW {
				line += ":ro"
			}
			vols = append(vols, line)
		}
		if len(vols) > 0 {
			svc["volumes"] = vols
		}
		services[s.Name] = svc
	}
	doc := map[string]any{
		"services": services,
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return ""
	}
	return string(out)
}
