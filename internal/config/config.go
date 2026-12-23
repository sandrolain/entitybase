package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

type Config struct {
	DataAddress     string          `yaml:"data_address"`
	AdminAddress    string          `yaml:"admin_address"`
	DataDir         string          `yaml:"data_dir"`
	BusyTimeout     time.Duration   `yaml:"busy_timeout"`
	Synchronous     string          `yaml:"synchronous"`
	ReadPoolSize    int             `yaml:"read_pool_size"`
	ShutdownTimeout time.Duration   `yaml:"shutdown_timeout"`
	MaxBodySize     int64           `yaml:"max_body_size"`
	Telemetry       TelemetryConfig `yaml:"telemetry"`
}
type TelemetryConfig struct {
	OTLPEndpoint string            `yaml:"otlp_endpoint"`
	Insecure     bool              `yaml:"insecure"`
	Headers      map[string]string `yaml:"headers"`
}

func Defaults() Config {
	return Config{DataAddress: "127.0.0.1:8080", AdminAddress: "127.0.0.1:8081", DataDir: "./data", BusyTimeout: 5 * time.Second, Synchronous: "NORMAL", ReadPoolSize: 4, ShutdownTimeout: 10 * time.Second, MaxBodySize: 10 << 20, Telemetry: TelemetryConfig{Headers: map[string]string{}}}
}

// Load reads an optional YAML file, applies ENTITYBASE_* overrides, and validates the result.
func Load(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, err
		}
		if err = yaml.UnmarshalWithOptions(b, &c, yaml.Strict()); err != nil {
			return Config{}, err
		}
	}
	set := func(key string, dst *string) {
		if v, ok := os.LookupEnv("ENTITYBASE_" + key); ok {
			*dst = v
		}
	}
	set("DATA_ADDRESS", &c.DataAddress)
	set("ADMIN_ADDRESS", &c.AdminAddress)
	set("DATA_DIR", &c.DataDir)
	set("SYNCHRONOUS", &c.Synchronous)
	set("TELEMETRY_OTLP_ENDPOINT", &c.Telemetry.OTLPEndpoint)
	for key, dst := range map[string]*time.Duration{"BUSY_TIMEOUT": &c.BusyTimeout, "SHUTDOWN_TIMEOUT": &c.ShutdownTimeout} {
		if v, ok := os.LookupEnv("ENTITYBASE_" + key); ok {
			d, e := time.ParseDuration(v)
			if e != nil {
				return Config{}, fmt.Errorf("%s: %w", key, e)
			}
			*dst = d
		}
	}
	if v, ok := os.LookupEnv("ENTITYBASE_READ_POOL_SIZE"); ok {
		n, e := strconv.Atoi(v)
		if e != nil {
			return Config{}, e
		}
		c.ReadPoolSize = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_MAX_BODY_SIZE"); ok {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil {
			return Config{}, e
		}
		c.MaxBodySize = n
	}
	if v, ok := os.LookupEnv("ENTITYBASE_TELEMETRY_INSECURE"); ok {
		b, e := strconv.ParseBool(v)
		if e != nil {
			return Config{}, e
		}
		c.Telemetry.Insecure = b
	}
	if v, ok := os.LookupEnv("ENTITYBASE_TELEMETRY_HEADERS"); ok {
		c.Telemetry.Headers = map[string]string{}
		for _, p := range strings.Split(v, ",") {
			kv := strings.SplitN(p, "=", 2)
			if len(kv) != 2 {
				return Config{}, fmt.Errorf("invalid telemetry header %q", p)
			}
			c.Telemetry.Headers[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return c, c.Validate()
}
func (c Config) Validate() error {
	if c.DataAddress == "" || c.AdminAddress == "" || c.DataDir == "" {
		return fmt.Errorf("addresses and data_dir are required")
	}
	if c.BusyTimeout < 0 || c.ShutdownTimeout <= 0 || c.ReadPoolSize < 1 || c.MaxBodySize < 1 {
		return fmt.Errorf("timeouts, pool size, and body size must be positive")
	}
	if c.Synchronous != "NORMAL" && c.Synchronous != "FULL" {
		return fmt.Errorf("synchronous must be NORMAL or FULL")
	}
	return nil
}
