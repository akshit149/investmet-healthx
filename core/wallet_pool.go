package core

import (
	"context"
	"fmt"
	"strings"

	sdkcore "github.com/InvestNetwork/investnet-go-sdk/core"
	sdkconfig "github.com/InvestNetwork/investnet-go-sdk/core/config"

	"github.com/InvestNetwork/investnet-dvpnhealthx/config"
)

// SessionWallet is a leased execution identity for one direct-session health check.
type SessionWallet struct {
	Name   string
	Client *sdkcore.Client
}

func (c *Context) SetupWalletPool(_ context.Context, cfg *config.Config, walletNames []string) error {
	normalized := normalizeWalletNames(walletNames)
	if len(normalized) == 0 {
		return fmt.Errorf("wallet pool is empty")
	}

	pool := make(chan *SessionWallet, len(normalized))
	for _, walletName := range normalized {
		client, err := newWalletClient(cfg.Config, walletName)
		if err != nil {
			return fmt.Errorf("creating client for wallet %q: %w", walletName, err)
		}

		pool <- &SessionWallet{
			Name:   walletName,
			Client: client,
		}
	}

	c.walletPool = pool

	return nil
}

func (c *Context) AcquireWallet(ctx context.Context) (*SessionWallet, error) {
	if c.walletPool == nil {
		return nil, fmt.Errorf("wallet pool is not configured")
	}

	select {
	case wallet := <-c.walletPool:
		return wallet, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("acquiring wallet: %w", ctx.Err())
	}
}

func (c *Context) ReleaseWallet(wallet *SessionWallet) {
	if wallet == nil || c.walletPool == nil {
		return
	}

	c.walletPool <- wallet
}

func normalizeWalletNames(names []string) []string {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}

	return out
}

func newWalletClient(cfg *sdkconfig.Config, fromName string) (*sdkcore.Client, error) {
	cloned := cloneSDKConfig(cfg)
	cloned.Tx.FromName = fromName
	cloned.Tx.AuthzGranterAddr = ""

	client, err := sdkcore.NewClientFromConfig(cloned)
	if err != nil {
		return nil, err
	}

	client.Seal()

	return client, nil
}

func cloneSDKConfig(cfg *sdkconfig.Config) *sdkconfig.Config {
	return &sdkconfig.Config{
		Keyring: &sdkconfig.KeyringConfig{
			Backend: cfg.Keyring.Backend,
			HomeDir: cfg.Keyring.HomeDir,
			Input:   cfg.Keyring.Input,
			Name:    cfg.Keyring.Name,
		},
		Query: &sdkconfig.QueryConfig{
			Prove:         cfg.Query.Prove,
			RetryAttempts: cfg.Query.RetryAttempts,
			RetryDelay:    cfg.Query.RetryDelay,
		},
		RPC: &sdkconfig.RPCConfig{
			Addrs:   append([]string(nil), cfg.RPC.Addrs...),
			ChainID: cfg.RPC.ChainID,
			Headers: cloneStringMap(cfg.RPC.Headers),
			Timeout: cfg.RPC.Timeout,
		},
		Tx: &sdkconfig.TxConfig{
			AuthzGranterAddr:       cfg.Tx.AuthzGranterAddr,
			BroadcastRetryAttempts: cfg.Tx.BroadcastRetryAttempts,
			BroadcastRetryDelay:    cfg.Tx.BroadcastRetryDelay,
			FeeGranterAddr:         cfg.Tx.FeeGranterAddr,
			FromName:               cfg.Tx.FromName,
			GasAdjustment:          cfg.Tx.GasAdjustment,
			GasPrices:              cfg.Tx.GasPrices,
			Gas:                    cfg.Tx.Gas,
			QueryRetryAttempts:     cfg.Tx.QueryRetryAttempts,
			QueryRetryDelay:        cfg.Tx.QueryRetryDelay,
			SimulateAndExecute:     cfg.Tx.SimulateAndExecute,
		},
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
