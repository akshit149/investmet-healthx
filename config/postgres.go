package config

import (
	"errors"

	"github.com/spf13/pflag"
)

type PostgresConfig struct {
	URI             string `mapstructure:"uri"`
	MaxOpenConns    int    `mapstructure:"max_open_conns"`
	MaxIdleConns    int    `mapstructure:"max_idle_conns"`
	ConnMaxLifetime string `mapstructure:"conn_max_lifetime"`
}

func (c *PostgresConfig) SetForFlags(f *pflag.FlagSet) {
	f.StringVar(&c.URI, "postgres.uri", c.URI, "postgres connection URI")
	f.IntVar(&c.MaxOpenConns, "postgres.max-open-conns", c.MaxOpenConns, "max number of open postgres connections")
	f.IntVar(&c.MaxIdleConns, "postgres.max-idle-conns", c.MaxIdleConns, "max number of idle postgres connections")
	f.StringVar(&c.ConnMaxLifetime, "postgres.conn-max-lifetime", c.ConnMaxLifetime, "max lifetime for postgres connections (e.g. 30m, 1h)")
}

func (c *PostgresConfig) Validate() error {
	if c.URI == "" {
		return errors.New("uri cannot be empty")
	}
	if c.MaxOpenConns <= 0 {
		return errors.New("max_open_conns must be greater than zero")
	}
	if c.MaxIdleConns < 0 {
		return errors.New("max_idle_conns cannot be negative")
	}
	if c.ConnMaxLifetime == "" {
		return errors.New("conn_max_lifetime cannot be empty")
	}

	return nil
}

func DefaultPostgresConfig() *PostgresConfig {
	return &PostgresConfig{
		URI:             "postgres://postgres:postgres@localhost:5432/healthx?sslmode=disable",
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: "30m",
	}
}
