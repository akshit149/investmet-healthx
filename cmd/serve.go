package cmd

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/InvestNetwork/investnet-go-sdk/process"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/InvestNetwork/investnet-dvpnhealthx/api"
	"github.com/InvestNetwork/investnet-dvpnhealthx/config"
	"github.com/InvestNetwork/investnet-dvpnhealthx/core"
	"github.com/InvestNetwork/investnet-dvpnhealthx/workers"
)

// NewServeCmd returns a new command for serving the healthx API.
func NewServeCmd(cfg *config.Config) *cobra.Command {
	// Default maximum price for a node.
	batchSize := 5
	walletsCSV := cfg.Tx.GetFromName()

	// Define the serve command.
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the healthx API server",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()

			// Create a new process manager and router.
			manager := process.NewManager("manager")
			gin.SetMode(gin.ReleaseMode)
			router := gin.Default()

			var (
				c         *core.Context
				inspector *workers.Inspector
			)

			// Function to set up everything before starting the server.
			setupFunc := func(ctx context.Context) error {
				return manager.Setup(ctx, func() error {
					// Create a new context and set it up.
					c = core.NewContext()
					if err := c.Setup(ctx, cfg); err != nil {
						return fmt.Errorf("setting up context: %w", err)
					}

					walletNames := parseWalletNames(walletsCSV)
					if len(walletNames) == 0 {
						return fmt.Errorf("wallet pool cannot be empty")
					}
					if err := c.SetupWalletPool(ctx, cfg, walletNames); err != nil {
						return fmt.Errorf("setting up wallet pool: %w", err)
					}

					c.Seal()

					// Define the CORS middleware to allow cross-origin requests.
					middlewares := []gin.HandlerFunc{
						cors.New(
							cors.Config{
								AllowAllOrigins: true,
								AllowMethods:    []string{http.MethodGet, http.MethodPost},
							},
						),
					}

					// Apply the CORS middleware to the router.
					router.Use(middlewares...)

					// Register the routes related to node health checks.
					api.RegisterRoutes(router, c)

					// Initialize the native node health inspector worker with specified batch size
					inspector = workers.NewInspector(c, 10*time.Minute).WithBatchSize(batchSize)

					return nil
				})
			}

			// Function to start the server.
			startFunc := func(parent context.Context) (context.Context, error) {
				return manager.Start(parent, func(ctx context.Context) error {
					// Create a new ListenConfig
					lc := &net.ListenConfig{}

					// Create a TCP listener for the configured address.
					l, err := lc.Listen(ctx, "tcp", cfg.API.GetAddr())
					if err != nil {
						return fmt.Errorf("creating listener on %q: %w", cfg.API.GetAddr(), err)
					}

					// Configure the HTTP server
					server := &http.Server{
						Handler:           router,
						ReadHeaderTimeout: 5 * time.Second,
					}

					// Start serving the HTTP requests on the listener in a goroutine.
					manager.Go(ctx, func() error {
						if err := server.Serve(l); err != nil {
							return fmt.Errorf("serving: %w", err)
						}

						return nil
					})

					// Manage graceful shutdown when the context is cancelled.
					manager.Go(ctx, func() error {
						defer func() {
							_ = l.Close()
						}()

						<-ctx.Done()

						return ctx.Err()
					})

					// Start the native node health inspector worker
					manager.Go(ctx, func() error {
						return inspector.Run(ctx)
					})

					return nil
				})
			}

			// Wait function to handle the waiting logic after the server is started.
			waitFunc := func(ctx context.Context) error {
				return manager.Wait(ctx, nil)
			}

			// Stop function to handle the stopping logic when the server is shutting down.
			stopFunc := func() error {
				if err := manager.Stop(nil); err != nil {
					return err
				}

				if c != nil {
					if err := c.Close(); err != nil {
						return fmt.Errorf("closing context resources: %w", err)
					}
				}

				return nil
			}

			// Perform setup before starting the server.
			if err := setupFunc(ctx); err != nil {
				return fmt.Errorf("setting up manager: %w", err)
			}

			// Create an error group for concurrent error handling.
			eg, ctx := errgroup.WithContext(ctx)

			// Goroutine to handle the server start and wait logic.
			eg.Go(func() error {
				ctx, err := startFunc(ctx)
				if err != nil {
					return fmt.Errorf("starting manager: %w", err)
				}

				if err := waitFunc(ctx); err != nil {
					return fmt.Errorf("waiting manager: %w", err)
				}

				return nil
			})

			// Goroutine to handle the stop logic when the context is done.
			eg.Go(func() error {
				<-ctx.Done()
				if err := stopFunc(); err != nil {
					return fmt.Errorf("stopping manager: %w", err)
				}

				return nil
			})

			// Wait for all goroutines to finish.
			if err := eg.Wait(); err != nil {
				return fmt.Errorf("waiting group: %w", err)
			}

			return nil
		},
	}

	// Set flags for the command from the configuration.
	cfg.SetForFlags(cmd.Flags())

	// Define the batch-size flag for the inspector worker.
	cmd.Flags().IntVarP(&batchSize, "batch-size", "b", batchSize, "number of nodes to inspect concurrently")
	cmd.Flags().StringVar(&walletsCSV, "wallets", walletsCSV, "comma-separated wallet key names for direct-session health checks")

	return cmd
}

func parseWalletNames(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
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
