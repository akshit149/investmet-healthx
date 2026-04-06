package node

import (
	"encoding/json"
	"fmt"
	"net/http"

	v1 "github.com/InvestNetwork/investnet-blockchain/types/v1"
	"github.com/InvestNetwork/investnet-go-sdk/libs/log"
	"github.com/InvestNetwork/investnet-go-sdk/types"
	"github.com/gin-gonic/gin"

	"github.com/InvestNetwork/investnet-dvpnhealthx/core"
	"github.com/InvestNetwork/investnet-dvpnhealthx/database"
)

func decodeHealthPayload(output []byte) (map[string]interface{}, error) {
	var health map[string]interface{}
	if err := json.Unmarshal(output, &health); err != nil {
		return nil, fmt.Errorf("unmarshaling inspection output: %w", err)
	}

	return health, nil
}

func compactHealthCheck(item database.HealthCheck) gin.H {
	return gin.H{
		"node_addr":       item.NodeAddr,
		"status":          item.Status,
		"failure_phase":   item.FailurePhase,
		"chain_active":    item.ChainActive,
		"api_port_open":   item.APIPortOpen,
		"session_started": item.SessionStarted,
		"handshake_ok":    item.HandshakeOK,
		"wg_tunnel_ok":    item.WGTunnelOK,
		"tcp_ok":          item.TCPOK,
		"udp_ok":          item.UDPOK,
		"latency_ms":      item.LatencyMS,
		"endpoint_used":   item.EndpointUsed,
		"observed_at":     item.ObservedAt,
		"updated_at":      item.UpdatedAt,
	}
}

func handlerGetNode(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req, err := NewRequestGetNode(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))

			return
		}

		output, inspectErr := c.NativeInspect(ctx, req.URI.Addr)
		if err := c.SaveInspectionResult(ctx, req.URI.Addr, "api", output, inspectErr); err != nil {
			err := fmt.Errorf("persisting inspection output: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))
			return
		}
		if inspectErr != nil {
			err := fmt.Errorf("inspecting node: %w", inspectErr)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(3, err))
			return
		}

		health, err := decodeHealthPayload(output)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(4, err))

			return
		}

		log.Info("On-demand node inspection completed", "addr", req.URI.Addr, "payload", string(output))
		ctx.JSON(http.StatusOK, types.NewResponseResult(gin.H{
			"addr":   req.URI.Addr,
			"health": health,
		}))
	}
}

func handlerGetNodes(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		_, err := NewRequestGetNodes(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))

			return
		}

		nodes, _, err := c.Client().Nodes(ctx, v1.StatusActive, nil)
		if err != nil {
			err := fmt.Errorf("querying active nodes from blockchain: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))

			return
		}

		items := make([]gin.H, 0, len(nodes))
		for _, n := range nodes {
			items = append(items, gin.H{
				"addr":         n.Address,
				"status":       n.Status.String(),
				"remote_addrs": n.RemoteAddrs,
				"gigabyte_price": func() string {
					if len(n.GigabytePrices) == 0 {
						return ""
					}

					return n.GigabytePrices[0].String()
				}(),
			})
		}

		ctx.JSON(http.StatusOK, types.NewResponseResult(items))
	}
}

func handlerInspectNode(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req, err := NewRequestInspectNode(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))

			return
		}

		output, inspectErr := c.NativeInspect(ctx, req.Body.Addr)
		if err := c.SaveInspectionResult(ctx, req.Body.Addr, "manual", output, inspectErr); err != nil {
			err := fmt.Errorf("persisting inspection output: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))
			return
		}
		if inspectErr != nil {
			err := fmt.Errorf("inspecting node: %w", inspectErr)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(3, err))
			return
		}

		health, err := decodeHealthPayload(output)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(4, err))

			return
		}

		log.Info("Manual node inspection completed", "addr", req.Body.Addr, "payload", string(output))
		ctx.JSON(http.StatusCreated, types.NewResponseResult(gin.H{
			"addr":   req.Body.Addr,
			"health": health,
		}))
	}
}

func handlerGetLatestNodes(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req, err := NewRequestGetNodes(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))
			return
		}

		items, err := c.Store().ListLatestHealthChecks(ctx, req.Query.Limit, req.Query.Offset, req.Query.Status)
		if err != nil {
			err := fmt.Errorf("querying latest health checks: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))
			return
		}

		if !req.Query.Verbose {
			compact := make([]gin.H, 0, len(items))
			for _, item := range items {
				compact = append(compact, compactHealthCheck(item))
			}
			ctx.JSON(http.StatusOK, types.NewResponseResult(compact))
			return
		}

		ctx.JSON(http.StatusOK, types.NewResponseResult(items))
	}
}

func handlerGetLatestNode(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req, err := NewRequestGetNode(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))
			return
		}

		item, err := c.Store().GetLatestHealthCheck(ctx, req.URI.Addr)
		if err != nil {
			err := fmt.Errorf("querying latest node health: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))
			return
		}
		if item == nil {
			ctx.JSON(http.StatusNotFound, types.NewResponseError(3, fmt.Errorf("no health data found for node %q", req.URI.Addr)))
			return
		}

		if !req.Query.Verbose {
			ctx.JSON(http.StatusOK, types.NewResponseResult(compactHealthCheck(*item)))
			return
		}

		ctx.JSON(http.StatusOK, types.NewResponseResult(item))
	}
}

func handlerGetNodeHistory(c *core.Context) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		req, err := NewRequestGetNodeHistory(ctx)
		if err != nil {
			err := fmt.Errorf("parsing request from context: %w", err)
			ctx.JSON(http.StatusBadRequest, types.NewResponseError(1, err))
			return
		}

		items, err := c.Store().ListHealthCheckHistory(ctx, req.URI.Addr, req.Query.Limit)
		if err != nil {
			err := fmt.Errorf("querying node health history: %w", err)
			ctx.JSON(http.StatusInternalServerError, types.NewResponseError(2, err))
			return
		}

		if !req.Query.Verbose {
			compact := make([]gin.H, 0, len(items))
			for _, item := range items {
				compact = append(compact, compactHealthCheck(item))
			}
			ctx.JSON(http.StatusOK, types.NewResponseResult(gin.H{
				"addr":    req.URI.Addr,
				"history": compact,
			}))
			return
		}

		ctx.JSON(http.StatusOK, types.NewResponseResult(gin.H{
			"addr":    req.URI.Addr,
			"history": items,
		}))
	}
}
