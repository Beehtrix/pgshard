package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const defaultListenAddr = ":6161"
const defaultQueryTimeout = 5 * time.Second

type Config struct {
	ListenAddr   string        `yaml:"listen_addr"`
	ShardKey     string        `yaml:"shard_key"`
	QueryTimeout time.Duration `yaml:"query_timeout"`
	Shards       []ShardConfig `yaml:"shards"`
	Agents       []AgentConfig `yaml:"agents"`
}

type ShardConfig struct {
	Name string `yaml:"name"`
	Addr string `yaml:"addr"`
}

type AgentConfig struct {
	ID         string   `yaml:"id"`
	Operations []string `yaml:"operations"`
	Tables     []string `yaml:"tables"`
}

var knownOperations = map[string]bool{
	"SELECT": true,
	"INSERT": true,
	"UPDATE": true,
	"DELETE": true,
	"*":      true,
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var cfg Config

	decoder := yaml.NewDecoder(bytes.NewReader(b))
	decoder.KnownFields(true)

	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultListenAddr
	}

	if cfg.QueryTimeout == 0 {
		cfg.QueryTimeout = defaultQueryTimeout
	}

	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return &cfg, nil
}

func validate(c *Config) error {
	if c.ShardKey == "" {
		return fmt.Errorf("shard_key is required")
	}

	if len(c.Shards) == 0 {
		return fmt.Errorf("at least one shard is required")
	}

	seenShard := make(map[string]bool, len(c.Shards))
	for i, s := range c.Shards {
		if s.Name == "" || s.Addr == "" {
			return fmt.Errorf("shard %d: name and addr are required", i)
		}
		if seenShard[s.Name] {
			return fmt.Errorf("duplicate shard name %q", s.Name)
		}
		seenShard[s.Name] = true
	}

	if len(c.Agents) > 0 {
		seenAgent := make(map[string]bool, len(c.Agents))
		for i, a := range c.Agents {
			if a.ID == "" {
				return fmt.Errorf("agent %d: id is required", i)
			}
			if seenAgent[a.ID] {
				return fmt.Errorf("duplicate agent id %q", a.ID)
			}
			seenAgent[a.ID] = true

			for _, op := range a.Operations {
				if !knownOperations[strings.ToUpper(op)] {
					return fmt.Errorf("agent %q: unknown operation %q", a.ID, op)
				}
			}
		}
	}

	return nil
}
