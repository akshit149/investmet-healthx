package core

import (
	"context"
	"fmt"

	"github.com/InvestNetwork/investnet-go-sdk/core"
	"github.com/InvestNetwork/investnet-go-sdk/libs/log"

	"github.com/InvestNetwork/investnet-dvpnhealthx/config"
	"github.com/InvestNetwork/investnet-dvpnhealthx/database"
)

func (c *Context) SetupClient(_ context.Context, cfg *config.Config) error {
	cc, err := core.NewClientFromConfig(cfg.Config)
	if err != nil {
		return fmt.Errorf("creating client from config: %w", err)
	}

	// Seal the client.
	cc.Seal()

	// Assign the initialized client to the context.
	c.WithClient(cc)

	return nil
}

func (c *Context) Setup(ctx context.Context, cfg *config.Config) error {
	log.Info("Setting up blockchain client")

	if err := c.SetupClient(ctx, cfg); err != nil {
		return fmt.Errorf("setting up blockchain client: %w", err)
	}
	log.Info("Setting up postgres store")
	if err := c.SetupStore(ctx, cfg); err != nil {
		return fmt.Errorf("setting up postgres store: %w", err)
	}

	return nil
}

func (c *Context) SetupStore(ctx context.Context, cfg *config.Config) error {
	store, err := database.NewStore(ctx, cfg.Postgres)
	if err != nil {
		return fmt.Errorf("creating postgres store: %w", err)
	}

	c.WithStore(store)

	return nil
}
